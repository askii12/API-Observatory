import { describe, expect, it } from "vitest";
import { fakeFetch, VALID_KEY } from "../test-utils";
import { ApiClient, ApiError } from "./client";

describe("ApiClient", () => {
  it("sends the key only in the Authorization header", async () => {
    const fetchFn = fakeFetch({ "/api/v1/monitors": [] });
    await new ApiClient(VALID_KEY, fetchFn).listMonitors();

    const call = fetchFn.calls[0]!;
    expect((call.init?.headers as Record<string, string>).Authorization).toBe(`Bearer ${VALID_KEY}`);
    expect(call.url.toString()).not.toContain(VALID_KEY);
  });

  it("turns error responses into ApiError with the API's message", async () => {
    const fetchFn = fakeFetch({
      "/api/v1/monitors": () => ({ status: 403, body: { error: "insufficient role" } }),
    });
    const error = await new ApiClient(VALID_KEY, fetchFn).listMonitors().catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ status: 403, message: "insufficient role" });
  });

  it("reports an unreachable API as status 0", async () => {
    const failing = (async () => {
      throw new TypeError("Failed to fetch");
    }) as typeof fetch;
    await expect(new ApiClient(VALID_KEY, failing).listMonitors()).rejects.toMatchObject({ status: 0 });
  });

  it("asks analytics for a fixed range and bucket", async () => {
    const fetchFn = fakeFetch({ "/api/v1/monitors/m1/analytics": {} });
    await new ApiClient(VALID_KEY, fetchFn).getAnalytics("m1", "7d");

    const query = fetchFn.calls[0]!.url.searchParams;
    expect(query.get("bucket")).toBe("1h");
    const span = Date.parse(query.get("to")!) - Date.parse(query.get("from")!);
    expect(span).toBe(7 * 24 * 3600_000);
  });
});
