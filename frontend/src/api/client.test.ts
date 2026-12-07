import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ApiError,
  enrollDevice,
  getWebSocketURL,
  requestOTP,
  verifyOTP,
} from "./client";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("authentication API requests", () => {
  it("uses only the one-time WebSocket ticket in the connection URL", () => {
    const url = new URL(getWebSocketURL("opaque-ticket-value"));
    expect(url.protocol).toBe("ws:");
    expect(url.pathname).toBe("/ws");
    expect(url.searchParams.get("ticket")).toBe("opaque-ticket-value");
    expect(url.searchParams.has("access_token")).toBe(false);
    expect(url.searchParams.has("refresh_token")).toBe(false);
  });

  it("requests a verification code using the backend email JSON contract", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ status: "accepted" }), {
        status: 202,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    await expect(requestOTP("alice@example.test")).resolves.toEqual({
      status: "accepted",
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("http://127.0.0.1:8080/auth/otp/request");
    expect(init.method).toBe("POST");
    expect(new Headers(init.headers).get("Content-Type")).toBe("application/json");
    expect(init.body).toBe(JSON.stringify({ email: "alice@example.test" }));
  });

  it("parses the backend OTP verification response", async () => {
    const response = {
      email_verified: true,
      enrollment_token: "enrollment-token",
      user: { id: "user-1", email: "alice@example.test" },
    };
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(response), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    await expect(
      verifyOTP("alice@example.test", "012345"),
    ).resolves.toEqual(response);
  });

  it("enrolls both public device keys without sending private key material", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          device_id: "device-id",
          session_id: "session-id",
          access_token: "access",
          refresh_token: "refresh",
        }),
        { status: 201, headers: { "Content-Type": "application/json" } },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);
    await enrollDevice("enrollment", "browser", "identity-public", "encryption-public", 7);
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(init.body).toBe(
      JSON.stringify({
        enrollment_token: "enrollment",
        device_name: "browser",
        identity_key_public: "identity-public",
        encryption_key_public: "encryption-public",
        registration_id: 7,
      }),
    );
    expect(init.body).not.toContain("private_key");
  });

  it("preserves backend rate-limit errors and status", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response("too many authentication attempts\n", {
          status: 429,
          headers: { "Content-Type": "text/plain; charset=utf-8" },
        }),
      ),
    );

    await expect(requestOTP("alice@example.test")).rejects.toMatchObject({
      message: "too many authentication attempts",
      status: 429,
    } satisfies Partial<ApiError>);
  });
});
