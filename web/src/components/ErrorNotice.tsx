import type { ApiError } from "../api/client";

export function ErrorNotice({ error }: { error: ApiError | undefined }) {
  if (!error) return null;
  const message =
    error.status === 403
      ? "Your API key does not allow this."
      : error.status === 0
        ? "The API cannot be reached. Retrying…"
        : error.message;
  return (
    <p role="alert" className="error">
      {message}
    </p>
  );
}
