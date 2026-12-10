package httptransport

import (
	"errors"
	"net/http"
	"strconv"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

// parsePagination reads the limit (1–100, default 20) and offset (default 0)
// query parameters. The error message is meant for the client.
func parsePagination(r *http.Request) (limit, offset int, err error) {
	limit, offset = defaultPageLimit, 0
	query := r.URL.Query()

	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > maxPageLimit {
			return 0, 0, errors.New("limit must be between 1 and 100")
		}
		limit = parsed
	}

	if value := query.Get("offset"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			return 0, 0, errors.New("offset must be a non-negative integer")
		}
		offset = parsed
	}

	return limit, offset, nil
}
