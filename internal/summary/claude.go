// Package summary writes AI incident summaries with the Claude API
// (ADR-0012). It is the only package that imports the Anthropic SDK.
package summary

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/metrics"
)

// DefaultModel writes summaries unless AI_SUMMARY_MODEL says otherwise.
const DefaultModel = "claude-opus-5-5"

// Timeout bounds one summary, retries included.
const Timeout = 60 * time.Second

// maxTokens leaves room for thinking; the summary itself is ~120 words.
const maxTokens = 16000

// Results for observatory_api_incident_summaries_total.
const (
	resultCompleted = "completed"
	resultRefused   = "refused"
	resultError     = "error"
)

// Claude writes summaries with the Messages API.
type Claude struct {
	client  anthropic.Client
	model   string
	tracer  trace.Tracer
	results *prometheus.CounterVec
	tokens  *prometheus.CounterVec
}

// NewClaude creates a summarizer. Credentials come from the SDK's usual
// sources (ANTHROPIC_API_KEY); opts are for tests. A nil registerer keeps
// the metrics unexported.
func NewClaude(model string, registerer prometheus.Registerer, opts ...option.RequestOption) *Claude {
	if model == "" {
		model = DefaultModel
	}
	c := &Claude{
		client: anthropic.NewClient(opts...),
		model:  model,
		tracer: otel.Tracer("github.com/askii12/api-observatory/internal/summary"),
		results: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: "api",
			Name:      "incident_summaries_total",
			Help:      "AI incident summaries requested: completed, refused or error (ADR-0012).",
		}, []string{"result"}),
		tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: "api",
			Name:      "incident_summary_tokens_total",
			Help:      "Claude API tokens used by incident summaries: input or output.",
		}, []string{"type"}),
	}
	for _, r := range []string{resultCompleted, resultRefused, resultError} {
		c.results.WithLabelValues(r)
	}
	if registerer != nil {
		registerer.MustRegister(c.results, c.tokens)
	}
	return c
}

// Summarize writes a summary of the incident. The span records the model
// and token counts, never the prompt or the summary.
func (c *Claude) Summarize(ctx context.Context, input domain.SummaryInput) (summary domain.IncidentSummary, err error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	ctx, span := c.tracer.Start(ctx, "summarise incident", trace.WithAttributes(
		attribute.String("incident.id", input.Incident.ID),
		attribute.String("summary.model", c.model),
	))
	defer func() {
		result := resultCompleted
		switch {
		case errors.Is(err, domain.ErrSummaryRefused):
			result = resultRefused
		case err != nil:
			result = resultError
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		c.results.WithLabelValues(result).Inc()
		span.End()
	}()

	message, err := c.client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:     c.model,
		MaxTokens: maxTokens,
		System:    []anthropic.BetaTextBlockParam{{Text: systemPrompt}},
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(Prompt(input)))},
		// Summarising needs little reasoning.
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortLow},
		// A declined request is retried by a model chosen for the refusal
		// category, within the same call.
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	})
	if err != nil {
		return domain.IncidentSummary{}, fmt.Errorf("call Claude API: %w", err)
	}

	c.tokens.WithLabelValues("input").Add(float64(message.Usage.InputTokens))
	c.tokens.WithLabelValues("output").Add(float64(message.Usage.OutputTokens))
	span.SetAttributes(
		attribute.String("summary.response_model", string(message.Model)),
		attribute.Int64("summary.input_tokens", message.Usage.InputTokens),
		attribute.Int64("summary.output_tokens", message.Usage.OutputTokens),
		attribute.String("summary.stop_reason", string(message.StopReason)),
	)

	if message.StopReason == anthropic.BetaStopReasonRefusal {
		return domain.IncidentSummary{}, fmt.Errorf("%w: %s", domain.ErrSummaryRefused, message.StopDetails.Category)
	}

	var text strings.Builder
	for _, block := range message.Content {
		if b, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			text.WriteString(b.Text)
		}
	}
	summaryText := strings.TrimSpace(text.String())
	if summaryText == "" {
		return domain.IncidentSummary{}, fmt.Errorf("empty summary (stop reason %s)", message.StopReason)
	}

	return domain.IncidentSummary{
		Text:         summaryText,
		Model:        string(message.Model),
		InputTokens:  message.Usage.InputTokens,
		OutputTokens: message.Usage.OutputTokens,
	}, nil
}

var _ domain.IncidentSummarizer = (*Claude)(nil)
