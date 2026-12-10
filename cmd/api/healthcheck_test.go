package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthcheckURL(t *testing.T) {
	tests := []struct {
		addr string
		want string
	}{
		{addr: ":8080", want: "http://127.0.0.1:8080/healthz"},
		{addr: "0.0.0.0:9000", want: "http://127.0.0.1:9000/healthz"},
		{addr: "[::]:8080", want: "http://[::1]:8080/healthz"},
		{addr: "127.0.0.1:18080", want: "http://127.0.0.1:18080/healthz"},
		{addr: "localhost:8080", want: "http://localhost:8080/healthz"},
	}

	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			got, err := healthcheckURL(tt.addr)
			if err != nil {
				t.Fatalf("healthcheckURL(%q) error = %v", tt.addr, err)
			}
			if got != tt.want {
				t.Errorf("healthcheckURL(%q) = %q, want %q", tt.addr, got, tt.want)
			}
		})
	}
}

func TestHealthcheckURLRejectsInvalidAddress(t *testing.T) {
	if _, err := healthcheckURL("8080"); err == nil {
		t.Fatal("healthcheckURL(\"8080\") error = nil, want error")
	}
}

func TestCheckHealth(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{name: "healthy", status: http.StatusOK},
		{name: "unhealthy", status: http.StatusServiceUnavailable, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/healthz" {
					t.Errorf("path = %q, want /healthz", r.URL.Path)
				}
				w.WriteHeader(tt.status)
			}))
			defer server.Close()

			err := checkHealth(context.Background(), server.URL+"/healthz")
			if (err != nil) != tt.wantErr {
				t.Errorf("checkHealth() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestCheckHealthFailsWhenServerIsDown(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL + "/healthz"
	server.Close()

	if err := checkHealth(context.Background(), url); err == nil {
		t.Fatal("checkHealth() error = nil, want connection error")
	}
}
