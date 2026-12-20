package httptransport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/askii12/api-observatory/internal/domain"
)

type MonitorHandler struct {
	repo  domain.MonitorRepository
	audit *Auditor
}

// NewMonitorHandler records changes with audit; nil records nothing.
func NewMonitorHandler(repo domain.MonitorRepository, audit *Auditor) *MonitorHandler {
	return &MonitorHandler{repo: repo, audit: audit}
}

type createMonitorRequest struct {
	Name            string `json:"name"`
	URL             string `json:"url"`
	IntervalSeconds *int   `json:"interval_seconds"`
	TimeoutMs       *int   `json:"timeout_ms"`
	Enabled         *bool  `json:"enabled"`

	alertFields
	SLOTarget optionalNumber `json:"slo_target"`
	publicFields
	assertionFields
	requestFields
	labelFields
}

type updateMonitorRequest struct {
	Name            string `json:"name"`
	URL             string `json:"url"`
	IntervalSeconds int    `json:"interval_seconds"`
	TimeoutMs       int    `json:"timeout_ms"`
	Enabled         *bool  `json:"enabled"`

	alertFields
	SLOTarget optionalNumber `json:"slo_target"`
	publicFields
	assertionFields
	requestFields
	labelFields
}

// alertFields are optional in both requests, so clients written before
// alerting existed keep working: omitted on create they take the defaults,
// omitted on update they keep the current values.
type alertFields struct {
	AlertsEnabled     *bool `json:"alerts_enabled"`
	FailureThreshold  *int  `json:"failure_threshold"`
	RecoveryThreshold *int  `json:"recovery_threshold"`
	// TLSExpiryDays: ADR-0017.
	TLSExpiryDays *int `json:"tls_expiry_days"`
	// ReminderMinutes: ADR-0023.
	ReminderMinutes *int `json:"reminder_minutes"`
}

// apply sets the fields that were given on monitor.
func (a alertFields) apply(monitor *domain.Monitor) {
	if a.AlertsEnabled != nil {
		monitor.AlertsEnabled = *a.AlertsEnabled
	}
	if a.FailureThreshold != nil {
		monitor.FailureThreshold = *a.FailureThreshold
	}
	if a.RecoveryThreshold != nil {
		monitor.RecoveryThreshold = *a.RecoveryThreshold
	}
	if a.TLSExpiryDays != nil {
		monitor.TLSExpiryDays = *a.TLSExpiryDays
	}
	if a.ReminderMinutes != nil {
		monitor.ReminderMinutes = *a.ReminderMinutes
	}
}

func (a alertFields) complete() bool {
	return a.AlertsEnabled != nil && a.FailureThreshold != nil && a.RecoveryThreshold != nil &&
		a.TLSExpiryDays != nil && a.ReminderMinutes != nil
}

// publicFields put a monitor on the public status page (ADR-0013). Like
// the alert fields, omitted on update they keep the current values;
// public_name null or blank clears it.
type publicFields struct {
	Public     *bool          `json:"public"`
	PublicName optionalString `json:"public_name"`
}

func (p publicFields) complete() bool {
	return p.Public != nil && p.PublicName.Set
}

// apply sets the fields that were given on monitor; ok is false for a
// public name that is too long.
func (p publicFields) apply(monitor *domain.Monitor) (ok bool) {
	if p.Public != nil {
		monitor.Public = *p.Public
	}
	if p.PublicName.Set {
		monitor.PublicName = nil
		if p.PublicName.Value != nil {
			name := strings.TrimSpace(*p.PublicName.Value)
			if utf8.RuneCountInString(name) > domain.MaxPublicNameLength {
				return false
			}
			if name != "" {
				monitor.PublicName = &name
			}
		}
	}
	return true
}

// assertionFields are the response assertions (ADR-0019). Omitted on
// update they keep the current values; [] and null clear them.
type assertionFields struct {
	ExpectedStatusCodes optionalInts   `json:"expected_status_codes"`
	BodyContains        optionalString `json:"body_contains"`
}

func (a assertionFields) complete() bool {
	return a.ExpectedStatusCodes.Set && a.BodyContains.Set
}

// apply sets the fields that were given on monitor; ok is false for an
// invalid value. Body text is kept exactly, spaces included.
func (a assertionFields) apply(monitor *domain.Monitor) (ok bool) {
	if a.ExpectedStatusCodes.Set {
		monitor.ExpectedStatusCodes = a.ExpectedStatusCodes.Value
	}
	codes, ok := domain.NormalizeStatusCodes(monitor.ExpectedStatusCodes)
	if !ok {
		return false
	}
	monitor.ExpectedStatusCodes = codes
	if a.BodyContains.Set {
		monitor.BodyContains = a.BodyContains.Value
	}
	return monitor.BodyContains == nil || domain.ValidBodyContains(*monitor.BodyContains)
}

// optionalInts tells an omitted list from one given; null counts as [].
type optionalInts struct {
	Set   bool
	Value []int
}

func (o *optionalInts) UnmarshalJSON(data []byte) error {
	o.Set = true
	o.Value = nil
	if string(data) == "null" {
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

// labelFields are the tags and status page group (ADR-0022). Omitted on
// update they keep the current values; [] or null clears tags, null or
// blank clears the group.
type labelFields struct {
	Tags        optionalStrings `json:"tags"`
	StatusGroup optionalString  `json:"status_group"`
}

// apply sets the given fields on monitor; ok is false for an invalid tag
// or a group that is too long.
func (f labelFields) apply(monitor *domain.Monitor) (ok bool) {
	if f.Tags.Set {
		if monitor.Tags, ok = domain.NormalizeTags(f.Tags.Value); !ok {
			return false
		}
	}
	if f.StatusGroup.Set {
		if monitor.StatusGroup, ok = domain.NormalizeStatusGroup(f.StatusGroup.Value); !ok {
			return false
		}
	}
	return true
}

// optionalStrings tells an omitted list from null, like optionalInts.
type optionalStrings struct {
	Set   bool
	Value []string
}

func (o *optionalStrings) UnmarshalJSON(data []byte) error {
	o.Set = true
	o.Value = nil
	if string(data) == "null" {
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

// requestFields are the method and headers of a check (ADR-0021). Omitted
// on update they keep the current values. Header values are write-only:
// in a given list, an entry without a value keeps the stored value of the
// header with that name.
type requestFields struct {
	Method  *string         `json:"method"`
	Headers optionalHeaders `json:"headers"`
}

type headerInput struct {
	Name  string  `json:"name"`
	Value *string `json:"value"`
}

// optionalHeaders tells an omitted list from null, which clears it.
type optionalHeaders struct {
	Set   bool
	Value []headerInput
}

func (o *optionalHeaders) UnmarshalJSON(data []byte) error {
	o.Set = true
	o.Value = nil
	if string(data) == "null" {
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

// apply sets the given fields on monitor, keeping values from stored for
// entries without one; ok is false for an invalid method or header, an
// unknown header without a value, or HEAD with a body assertion.
// valuesGiven reports whether any header value was sent.
func (f requestFields) apply(monitor *domain.Monitor, stored []domain.RequestHeader) (ok, valuesGiven bool) {
	if f.Method != nil {
		monitor.Method = *f.Method
	}
	if monitor.Method == "" {
		monitor.Method = domain.MethodGet
	}
	if !domain.ValidMethod(monitor.Method) {
		return false, false
	}

	if f.Headers.Set {
		headers := make([]domain.RequestHeader, 0, len(f.Headers.Value))
		for _, in := range f.Headers.Value {
			if in.Value != nil {
				valuesGiven = true
				headers = append(headers, domain.RequestHeader{Name: in.Name, Value: *in.Value})
				continue
			}
			name := domain.CanonicalHeaderName(in.Name)
			index := slices.IndexFunc(stored, func(h domain.RequestHeader) bool { return h.Name == name })
			if index < 0 {
				return false, valuesGiven
			}
			headers = append(headers, stored[index])
		}
		monitor.Headers = headers
	}
	headers, ok := domain.NormalizeHeaders(monitor.Headers)
	if !ok {
		return false, valuesGiven
	}
	monitor.Headers = headers

	// A HEAD response has no body to search.
	if monitor.Method == domain.MethodHead && monitor.BodyContains != nil {
		return false, valuesGiven
	}
	return true, valuesGiven
}

// optionalString tells an omitted field from null, like optionalNumber.
type optionalString struct {
	Set   bool
	Value *string
}

func (o *optionalString) UnmarshalJSON(data []byte) error {
	o.Set = true
	o.Value = nil
	if string(data) == "null" {
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

// optionalNumber tells an omitted field (Set false) from null (Set true,
// Value nil): on update, omitting slo_target keeps it and null clears it.
type optionalNumber struct {
	Set   bool
	Value *float64
}

func (o *optionalNumber) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var value float64
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	o.Value = &value
	return nil
}

func validSLOTarget(target *float64) bool {
	return target == nil || domain.ValidSLOTarget(*target)
}

func validTLSExpiryDays(days int) bool {
	return days >= 0 && days <= domain.MaxTLSExpiryDays
}

func validThreshold(value int) bool {
	return value >= 1 && value <= domain.MaxAlertThreshold
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{
		"error": message,
	})
}

// writeInternalError logs err with the request-scoped logger and responds
// with a generic 500. The cause (for example, a PostgreSQL error) is kept in
// the logs and never sent to the client.
func writeInternalError(
	w http.ResponseWriter,
	r *http.Request,
	message string,
	err error,
) {
	LoggerFromContext(r.Context()).ErrorContext(r.Context(), message, "error", err)
	writeError(w, http.StatusInternalServerError, message)
}

func decodeJSON(
	w http.ResponseWriter,
	r *http.Request,
	dst any,
) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(dst); err != nil {
		return err
	}

	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("request must contain only one JSON object")
	}

	return nil
}

func validURL(value string) bool {
	parsed, err := url.ParseRequestURI(value)
	if err != nil {
		return false
	}

	return (parsed.Scheme == "http" || parsed.Scheme == "https") &&
		parsed.Host != ""
}

func validMonitorInput(name, targetURL string, interval, timeout int) bool {
	return strings.TrimSpace(name) != "" &&
		len(name) <= 120 &&
		validURL(targetURL) &&
		interval >= 30 && interval <= 86400 &&
		timeout >= domain.MinMonitorTimeoutMs && timeout <= domain.MaxMonitorTimeoutMs
}

var uuidPattern = regexp.MustCompile(
	`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`,
)

func (h *MonitorHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req createMonitorRequest

	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	interval := 60
	if req.IntervalSeconds != nil {
		interval = *req.IntervalSeconds
	}

	timeout := 5000
	if req.TimeoutMs != nil {
		timeout = *req.TimeoutMs
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	if !validMonitorInput(req.Name, req.URL, interval, timeout) {
		writeError(w, http.StatusBadRequest, "invalid monitor fields")
		return
	}

	monitor := &domain.Monitor{
		Name:              strings.TrimSpace(req.Name),
		URL:               req.URL,
		IntervalSeconds:   interval,
		TimeoutMs:         timeout,
		Enabled:           enabled,
		AlertsEnabled:     true,
		FailureThreshold:  domain.DefaultFailureThreshold,
		RecoveryThreshold: domain.DefaultRecoveryThreshold,
		TLSExpiryDays:     domain.DefaultTLSExpiryDays,
		SLOTarget:         req.SLOTarget.Value,
		Tags:              []string{},
	}
	req.alertFields.apply(monitor)
	publicOK := req.publicFields.apply(monitor)
	assertionsOK := req.assertionFields.apply(monitor)
	requestOK, _ := req.requestFields.apply(monitor, nil)
	labelsOK := req.labelFields.apply(monitor)

	if !publicOK || !assertionsOK || !requestOK || !labelsOK || !validThreshold(monitor.FailureThreshold) || !validThreshold(monitor.RecoveryThreshold) ||
		!validSLOTarget(monitor.SLOTarget) || !validTLSExpiryDays(monitor.TLSExpiryDays) || !domain.ValidReminderMinutes(monitor.ReminderMinutes) {
		writeError(w, http.StatusBadRequest, "invalid monitor fields")
		return
	}

	if err := h.repo.Create(r.Context(), monitor); err != nil {
		writeInternalError(w, r, "failed to create monitor", err)
		return
	}
	h.audit.created(r, domain.AuditTargetMonitor, monitor.ID, monitor.Name)

	writeJSON(w, http.StatusCreated, monitor)
}

func (h *MonitorHandler) List(w http.ResponseWriter, r *http.Request) {
	// ?tag=a&tag=b: monitors with every tag (ADR-0022). An invalid tag can
	// never match, so it is an error rather than an empty list.
	tags := r.URL.Query()["tag"]
	if len(tags) > domain.MaxTagFilters {
		writeError(w, http.StatusBadRequest, "too many tag filters")
		return
	}
	for _, tag := range tags {
		if !domain.ValidTag(tag) {
			writeError(w, http.StatusBadRequest, "invalid tag")
			return
		}
	}

	monitors, err := h.repo.List(r.Context(), tags)
	if err != nil {
		writeInternalError(w, r, "failed to list monitors", err)
		return
	}

	writeJSON(w, http.StatusOK, monitors)
}

func (h *MonitorHandler) Get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}

	monitor, err := h.repo.GetByID(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to get monitor", err)
		return
	}

	writeJSON(w, http.StatusOK, monitor)
}

func (h *MonitorHandler) Update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}

	var req updateMonitorRequest

	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if req.Enabled == nil ||
		!validMonitorInput(req.Name, req.URL, req.IntervalSeconds, req.TimeoutMs) {
		writeError(w, http.StatusBadRequest, "invalid monitor fields")
		return
	}

	monitor := &domain.Monitor{
		ID:              id,
		Name:            strings.TrimSpace(req.Name),
		URL:             req.URL,
		IntervalSeconds: req.IntervalSeconds,
		TimeoutMs:       req.TimeoutMs,
		Enabled:         *req.Enabled,
	}

	// The current monitor: omitted alert fields, SLO target, public fields
	// and assertions keep their values, and the audit log compares with it.
	current, err := h.repo.GetByID(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to get monitor", err)
		return
	}
	monitor.AlertsEnabled = current.AlertsEnabled
	monitor.FailureThreshold = current.FailureThreshold
	monitor.RecoveryThreshold = current.RecoveryThreshold
	monitor.TLSExpiryDays = current.TLSExpiryDays
	monitor.ReminderMinutes = current.ReminderMinutes
	monitor.SLOTarget = current.SLOTarget
	monitor.Public = current.Public
	monitor.PublicName = current.PublicName
	monitor.ExpectedStatusCodes = current.ExpectedStatusCodes
	monitor.BodyContains = current.BodyContains
	monitor.Method = current.Method
	monitor.Headers = current.Headers
	monitor.Tags = current.Tags
	monitor.StatusGroup = current.StatusGroup
	req.alertFields.apply(monitor)
	if req.SLOTarget.Set {
		monitor.SLOTarget = req.SLOTarget.Value
	}

	publicOK := req.publicFields.apply(monitor)
	assertionsOK := req.assertionFields.apply(monitor)
	requestOK, valuesGiven := req.requestFields.apply(monitor, current.Headers)
	labelsOK := req.labelFields.apply(monitor)
	if !publicOK || !assertionsOK || !requestOK || !labelsOK || !validThreshold(monitor.FailureThreshold) || !validThreshold(monitor.RecoveryThreshold) ||
		!validSLOTarget(monitor.SLOTarget) || !validTLSExpiryDays(monitor.TLSExpiryDays) || !domain.ValidReminderMinutes(monitor.ReminderMinutes) {
		writeError(w, http.StatusBadRequest, "invalid monitor fields")
		return
	}

	err = h.repo.Update(r.Context(), monitor)

	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to update monitor", err)
		return
	}
	// Header values are never returned, so a new one is listed by hand.
	var extra []string
	if valuesGiven {
		extra = append(extra, "headers")
	}
	h.audit.updated(r, domain.AuditTargetMonitor, id, monitor.Name, current, monitor, extra...)

	writeJSON(w, http.StatusOK, monitor)
}

func (h *MonitorHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}

	// Read first: the audit log keeps the name of what was deleted.
	current, err := h.repo.GetByID(r.Context(), id)
	if err == nil {
		err = h.repo.Delete(r.Context(), id)
	}

	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to delete monitor", err)
		return
	}
	h.audit.deleted(r, domain.AuditTargetMonitor, id, current.Name)

	w.WriteHeader(http.StatusNoContent)
}

// ListTags returns the tags in use with their monitor counts (ADR-0022).
func (h *MonitorHandler) ListTags(w http.ResponseWriter, r *http.Request) {
	tags, err := h.repo.ListTags(r.Context())
	if err != nil {
		writeInternalError(w, r, "failed to list tags", err)
		return
	}
	writeJSON(w, http.StatusOK, tags)
}
