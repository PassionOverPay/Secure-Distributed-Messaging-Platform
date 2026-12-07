import {
  clearCurrentSession,
  getCurrentSession,
  saveCurrentSession,
  type StoredSession,
} from "./session-store";

const API_BASE_URL = (
  import.meta.env.VITE_API_BASE_URL || "http://127.0.0.1:8080"
).replace(/\/+$/, "");

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status?: number,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export function getWebSocketURL(ticket: string): string {
  const url = new URL(`${API_BASE_URL}/ws`);
  if (url.protocol === "https:") {
    url.protocol = "wss:";
  } else if (url.protocol === "http:") {
    url.protocol = "ws:";
  } else {
    throw new ApiError("The configured API address cannot establish a WebSocket connection.");
  }
  url.searchParams.set("ticket", ticket);
  return url.toString();
}

export interface OTPVerificationResponse {
  email_verified: boolean;
  enrollment_token: string;
  user: {
    id: string;
    email: string;
  };
}

export interface EnrolledSessionResponse {
  device_id: string;
  session_id: string;
  access_token: string;
  refresh_token: string;
}

type RefreshedSessionResponse = EnrolledSessionResponse;

interface RequestOptions {
  method?: string;
  body?: unknown;
  authenticated?: boolean;
}

let accessToken: string | null = null;
let refreshInProgress: Promise<boolean> | null = null;
let invalidationHandler: ((message: string) => void) | null = null;

export function setSessionInvalidationHandler(
  handler: ((message: string) => void) | null,
): void {
  invalidationHandler = handler;
}

export function setAccessToken(token: string | null): void {
  accessToken = token;
}

async function send<T>(
  path: string,
  options: RequestOptions,
  bearerToken?: string,
): Promise<T> {
  const headers = new Headers();
  let serializedBody: string | undefined;
  if (options.body !== undefined) {
    headers.set("Content-Type", "application/json");
    try {
      serializedBody = JSON.stringify(options.body);
    } catch {
      throw new ApiError("The request could not be serialized as JSON.");
    }
  }
  if (bearerToken) {
    headers.set("Authorization", `Bearer ${bearerToken}`);
  }

  let response: Response;
  try {
    response = await fetch(`${API_BASE_URL}${path}`, {
      method: options.method ?? "GET",
      headers,
      body: serializedBody,
    });
  } catch {
    throw new ApiError("Could not reach the API. Check that the backend is running.");
  }

  const responseText = response.status === 204 ? "" : await response.text();
  if (!response.ok) {
    throw new ApiError(
      responseText.trim() || `The API request failed (${response.status}).`,
      response.status,
    );
  }
  if (response.status === 204 || responseText.length === 0) {
    return undefined as T;
  }
  if (!response.headers.get("Content-Type")?.toLowerCase().includes("application/json")) {
    throw new ApiError("The API returned an unexpected response format.", response.status);
  }

  try {
    return JSON.parse(responseText) as T;
  } catch {
    throw new ApiError("The API returned invalid JSON.", response.status);
  }
}

async function invalidateSession(message: string): Promise<void> {
  setAccessToken(null);
  await clearCurrentSession();
  invalidationHandler?.(message);
}

async function performRefresh(): Promise<boolean> {
  const currentSession = await getCurrentSession();
  if (!currentSession) {
    await invalidateSession("Your session is no longer available. Sign in again.");
    return false;
  }

  let refreshed: RefreshedSessionResponse;
  try {
    refreshed = await send<RefreshedSessionResponse>("/auth/refresh", {
      method: "POST",
      body: { refresh_token: currentSession.refreshToken },
    });
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      await invalidateSession("Your session expired or was revoked. Sign in again.");
      return false;
    }
    throw error;
  }

  if (
    !refreshed.access_token ||
    !refreshed.refresh_token ||
    !refreshed.session_id
  ) {
    await invalidateSession("The API returned an invalid session. Sign in again.");
    return false;
  }

  const nextSession: StoredSession = {
    ...currentSession,
    sessionId: refreshed.session_id,
    refreshToken: refreshed.refresh_token,
  };
  try {
    await saveCurrentSession(nextSession);
  } catch {
    await invalidateSession("Could not save your renewed session. Sign in again.");
    return false;
  }
  setAccessToken(refreshed.access_token);
  return true;
}

export function refreshAccessToken(): Promise<boolean> {
  if (!refreshInProgress) {
    refreshInProgress = performRefresh().finally(() => {
      refreshInProgress = null;
    });
  }
  return refreshInProgress;
}

export async function apiRequest<T>(
  path: string,
  options: RequestOptions = {},
): Promise<T> {
  if (!options.authenticated) {
    return send<T>(path, options);
  }

  if (!accessToken && !(await refreshAccessToken())) {
    throw new ApiError("Your session is no longer active. Sign in again.", 401);
  }

  const requestAccessToken = accessToken;
  try {
    return await send<T>(path, options, requestAccessToken ?? undefined);
  } catch (error) {
    if (!(error instanceof ApiError) || error.status !== 401) {
      throw error;
    }
    if (accessToken === requestAccessToken && !(await refreshAccessToken())) {
      throw error;
    }
  }

  try {
    return await send<T>(path, options, accessToken ?? undefined);
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      await invalidateSession("Your session expired or was revoked. Sign in again.");
    }
    throw error;
  }
}

export function requestOTP(email: string): Promise<{ status: string }> {
  return apiRequest("/auth/otp/request", {
    method: "POST",
    body: { email },
  });
}

export function verifyOTP(
  email: string,
  code: string,
): Promise<OTPVerificationResponse> {
  return apiRequest("/auth/otp/verify", {
    method: "POST",
    body: { email, code },
  });
}

export function enrollDevice(
  enrollmentToken: string,
  deviceName: string,
  identityKeyPublic: string,
  encryptionKeyPublic: string,
  registrationId: number,
): Promise<EnrolledSessionResponse> {
  return apiRequest("/auth/devices/enroll", {
    method: "POST",
    body: {
      enrollment_token: enrollmentToken,
      device_name: deviceName,
      identity_key_public: identityKeyPublic,
      encryption_key_public: encryptionKeyPublic,
      registration_id: registrationId,
    },
  });
}

export function logoutRequest(): Promise<void> {
  return apiRequest("/auth/logout", {
    method: "POST",
    authenticated: true,
  });
}
