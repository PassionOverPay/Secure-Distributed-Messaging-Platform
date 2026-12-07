import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type PropsWithChildren,
} from "react";
import {
  ApiError,
  enrollDevice,
  logoutRequest,
  refreshAccessToken,
  requestOTP,
  setAccessToken,
  setSessionInvalidationHandler,
  verifyOTP,
} from "../../api/client";
import {
  clearCurrentSession,
  getCurrentSession,
  getDeviceIdentity,
  saveDeviceIdentity,
  saveCurrentSession,
  type AuthenticatedUser,
} from "../../api/session-store";
import { getOrCreateDeviceIdentity } from "./device-identity";

type AuthStatus = "loading" | "anonymous" | "authenticated";

interface AuthContextValue {
  status: AuthStatus;
  user: AuthenticatedUser | null;
  error: string | null;
  deviceNotice: string | null;
  requestCode: (email: string) => Promise<boolean>;
  verifyCode: (email: string, code: string) => Promise<boolean>;
  logout: () => Promise<void>;
  retrySessionRestore: () => Promise<void>;
  clearError: () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

function getErrorMessage(error: unknown): string {
  if (error instanceof ApiError || error instanceof Error) {
    return error.message;
  }
  return "Authentication could not be completed.";
}

export function AuthProvider({ children }: PropsWithChildren) {
  const [status, setStatus] = useState<AuthStatus>("loading");
  const [user, setUser] = useState<AuthenticatedUser | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [deviceNotice, setDeviceNotice] = useState<string | null>(null);

  const handleInvalidatedSession = useCallback((message: string) => {
    setUser(null);
    setStatus("anonymous");
    setError(message);
  }, []);

  const restoreSession = useCallback(async () => {
    setStatus("loading");
    setError(null);
    try {
      const currentSession = await getCurrentSession();
      if (!currentSession) {
        setUser(null);
        setStatus("anonymous");
        return;
      }
      const identity = await getDeviceIdentity(currentSession.user.id);
      setDeviceNotice(
        identity &&
          identity.identityVersion === undefined &&
          identity.encryptionPrivateKey === undefined &&
          identity.encryptionKeyPublic === undefined
          ? "This browser device needs an encryption-key upgrade. Sign out and complete email verification again to initialize it; do not clear browser data."
          : null,
      );
      setUser(currentSession.user);
      if (await refreshAccessToken()) {
        setStatus("authenticated");
      } else {
        setUser(null);
        setStatus("anonymous");
      }
    } catch (restoreError) {
      setStatus("anonymous");
      setError(
        `Could not restore your session. ${getErrorMessage(restoreError)}`,
      );
    }
  }, []);

  useEffect(() => {
    setSessionInvalidationHandler(handleInvalidatedSession);
    void restoreSession();
    return () => setSessionInvalidationHandler(null);
  }, [handleInvalidatedSession, restoreSession]);

  const requestCode = useCallback(async (email: string) => {
    setError(null);
    try {
      await requestOTP(email);
      return true;
    } catch (requestError) {
      setError(getErrorMessage(requestError));
      return false;
    }
  }, []);

  const verifyCode = useCallback(async (email: string, code: string) => {
    setError(null);
    try {
      const verification = await verifyOTP(email, code);
      if (
        !verification.email_verified ||
        !verification.enrollment_token ||
        !verification.user.id ||
        !verification.user.email
      ) {
        throw new Error("The API returned an incomplete verification response.");
      }

      const previousIdentity = await getDeviceIdentity(verification.user.id);
      const isLegacyIdentity =
        previousIdentity !== undefined &&
        previousIdentity.identityVersion === undefined &&
        previousIdentity.encryptionPrivateKey === undefined &&
        previousIdentity.encryptionKeyPublic === undefined;
      const identity = await getOrCreateDeviceIdentity(verification.user.id);
      const session = await enrollDevice(
        verification.enrollment_token,
        identity.deviceName,
        identity.identityKeyPublic,
        identity.encryptionKeyPublic,
        identity.registrationId,
      );
      if (!session.device_id || !session.session_id || !session.access_token || !session.refresh_token) {
        throw new Error("The API returned an incomplete device session.");
      }

      await saveDeviceIdentity({ ...identity, deviceId: session.device_id });
      const authenticatedUser = verification.user;
      await saveCurrentSession({
        id: "current",
        sessionId: session.session_id,
        refreshToken: session.refresh_token,
        user: authenticatedUser,
      });
      setAccessToken(session.access_token);
      setUser(authenticatedUser);
      setStatus("authenticated");
      setDeviceNotice(
        isLegacyIdentity
          ? "This browser device's encryption key was initialized while preserving its existing identity key. Key material is stored in this browser; clearing site data can make existing messages unreadable."
          : null,
      );
      return true;
    } catch (verificationError) {
      setError(getErrorMessage(verificationError));
      return false;
    }
  }, []);

  const logout = useCallback(async () => {
    setError(null);
    try {
      await logoutRequest();
    } catch (logoutError) {
      setError(getErrorMessage(logoutError));
      return;
    }

    setAccessToken(null);
    setUser(null);
    setStatus("anonymous");
    try {
      await clearCurrentSession();
    } catch {
      setError(
        "You have signed out, but browser session storage could not be cleared. Clear this site's data before sharing this device.",
      );
    }
  }, []);

  const clearError = useCallback(() => setError(null), []);
  const value = useMemo(
    () => ({
      status,
      user,
      error,
      deviceNotice,
      requestCode,
      verifyCode,
      logout,
      retrySessionRestore: restoreSession,
      clearError,
    }),
    [status, user, error, deviceNotice, requestCode, verifyCode, logout, restoreSession, clearError],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error("useAuth must be used within AuthProvider.");
  }
  return context;
}
