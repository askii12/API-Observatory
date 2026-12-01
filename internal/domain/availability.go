package domain

import "time"

type AvailabilityBucket struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`

	TotalChecks   int64 `json:"total_checks"`
	SuccessChecks int64 `json:"success_checks"`
	FailedChecks  int64 `json:"failed_checks"`

	AvailabilityRate *float64 `json:"availability_rate"`
}
