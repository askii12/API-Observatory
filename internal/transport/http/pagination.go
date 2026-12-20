package httptransport

import (
	"fmt"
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
	return parsePage(r, defaultPageLimit, maxPageLimit)
}

// parsePage is parsePagination with its own default and maximum limit.
func parsePage(r *http.Request, defaultLimit, maxLimit int) (limit, offset int, err error) {
	limit, offset = defaultLimit, 0
	query := r.URL.Query()

	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > maxLimit {
			return 0, 0, fmt.Errorf("limit must be between 1 and %d", maxLimit)
		}
		limit = parsed
	}

	if value := query.Get("offset"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			return 0, 0, fmt.Errorf("offset must be a non-negative integer")
		}
		offset = parsed
	}

	return limit, offset, nil
}
