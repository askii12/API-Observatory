# PostgreSQL adapter

SQL repositories and database connection management belong here.

Queries run inside a trace get a span each (see `tracing.go` and `docs/ARCHITECTURE.md`, "Tracing"). `Open` takes the tracer provider; tests pass `nil`.
