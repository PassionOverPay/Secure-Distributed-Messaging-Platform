import { ArrowLeft, LoaderCircle, Mail, MessageCircle } from "lucide-react";
import { useState, type FormEvent } from "react";
import { useAuth } from "./AuthProvider";

export function AuthPage() {
  const {
    error,
    requestCode,
    verifyCode,
    retrySessionRestore,
    clearError,
  } = useAuth();
  const [email, setEmail] = useState("");
  const [step, setStep] = useState<"email" | "code">("email");
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true);
    setNotice(null);
    clearError();
    try {
      if (step === "email") {
        if (await requestCode(email.trim())) {
          setEmail(email.trim());
          setStep("code");
        }
      } else {
        await verifyCode(email, code);
      }
    } finally {
      setBusy(false);
    }
  }

  async function resendCode() {
    setBusy(true);
    setNotice(null);
    clearError();
    try {
      if (await requestCode(email)) {
        setCode("");
        setNotice("A new code was sent. The previous code is no longer valid.");
      }
    } finally {
      setBusy(false);
    }
  }

  function useAnotherEmail() {
    setStep("email");
    setCode("");
    setNotice(null);
    clearError();
  }

  return (
    <main className="grid min-h-dvh place-items-center bg-[#f2f5f1] px-4 py-10 text-slate-800">
      <div className="w-full max-w-[440px]">
        <div className="mb-7 flex items-center justify-center gap-3">
          <span className="grid size-11 place-items-center rounded-xl bg-emerald-700 text-white shadow-sm shadow-emerald-900/15">
            <MessageCircle aria-hidden="true" size={22} />
          </span>
          <span>
            <span className="block text-xl font-semibold tracking-tight text-slate-900">
              notWhatsapp
            </span>
            <span className="block text-[10px] font-medium tracking-[0.12em] text-slate-400">
              MESSAGES, IN SYNC
            </span>
          </span>
        </div>

        <section className="rounded-2xl border border-slate-200/80 bg-white p-6 shadow-xl shadow-slate-900/5 sm:p-8">
          <h1 className="text-xl font-semibold tracking-tight text-slate-900">
            {step === "email" ? "Sign in to notWhatsapp" : "Check your email"}
          </h1>
          <p className="mt-2 text-sm leading-6 text-slate-500">
            {step === "email"
              ? "Enter your email and we’ll send you a one-time verification code."
              : `Enter the six-digit code sent to ${email}.`}
          </p>

          <form className="mt-6 space-y-4" onSubmit={submit}>
            {step === "email" ? (
              <label className="block">
                <span className="mb-1.5 block text-sm font-medium text-slate-700">
                  Email address
                </span>
                <span className="relative block">
                  <Mail
                    aria-hidden="true"
                    className="absolute top-1/2 left-3 -translate-y-1/2 text-slate-400"
                    size={17}
                  />
                  <input
                    autoComplete="email"
                    autoFocus
                    className="h-12 w-full rounded-xl border border-slate-200 bg-slate-50 pr-4 pl-10 text-sm outline-none transition placeholder:text-slate-400 focus:border-emerald-600/50 focus:bg-white focus:ring-4 focus:ring-emerald-700/5"
                    onChange={(event) => {
                      setEmail(event.target.value);
                      clearError();
                    }}
                    placeholder="you@example.com"
                    required
                    type="email"
                    value={email}
                  />
                </span>
              </label>
            ) : (
              <label className="block">
                <span className="mb-1.5 block text-sm font-medium text-slate-700">
                  Verification code
                </span>
                <input
                  autoComplete="one-time-code"
                  autoFocus
                  className="h-12 w-full rounded-xl border border-slate-200 bg-slate-50 px-4 text-center font-mono text-lg tracking-[0.45em] outline-none transition placeholder:text-slate-400 focus:border-emerald-600/50 focus:bg-white focus:ring-4 focus:ring-emerald-700/5"
                  inputMode="numeric"
                  maxLength={6}
                  onChange={(event) => {
                    setCode(event.target.value.replace(/\D/g, "").slice(0, 6));
                    clearError();
                  }}
                  pattern="[0-9]{6}"
                  placeholder="000000"
                  required
                  type="text"
                  value={code}
                />
              </label>
            )}

            {error && (
              <div
                aria-live="polite"
                className="rounded-xl border border-red-100 bg-red-50 px-3.5 py-3 text-sm text-red-700"
                role="alert"
              >
                {error}
                {error.startsWith("Could not restore your session.") && (
                  <button
                    className="ml-2 font-semibold underline underline-offset-2"
                    onClick={() => void retrySessionRestore()}
                    type="button"
                  >
                    Retry
                  </button>
                )}
              </div>
            )}

            {notice && (
              <p aria-live="polite" className="text-sm text-emerald-800">
                {notice}
              </p>
            )}

            <button
              className="flex h-12 w-full items-center justify-center gap-2 rounded-xl bg-emerald-700 px-4 text-sm font-semibold text-white shadow-sm transition hover:bg-emerald-800 disabled:cursor-not-allowed disabled:opacity-60"
              disabled={busy || (step === "code" && code.length !== 6)}
              type="submit"
            >
              {busy ? (
                <>
                  <LoaderCircle aria-hidden="true" className="animate-spin" size={17} />
                  {step === "email" ? "Sending code..." : "Verifying..."}
                </>
              ) : step === "email" ? (
                "Send verification code"
              ) : (
                "Verify and sign in"
              )}
            </button>
          </form>

          {step === "code" && (
            <div className="mt-5 flex items-center justify-between gap-3 text-sm">
              <button
                className="inline-flex items-center gap-1.5 font-medium text-slate-500 hover:text-slate-800 disabled:opacity-50"
                disabled={busy}
                onClick={() => void useAnotherEmail()}
                type="button"
              >
                <ArrowLeft aria-hidden="true" size={15} />
                Change email
              </button>
              <button
                className="font-semibold text-emerald-800 hover:text-emerald-900 disabled:opacity-50"
                disabled={busy}
                onClick={() => void resendCode()}
                type="button"
              >
                Resend code
              </button>
            </div>
          )}

          <p className="mt-6 border-t border-slate-100 pt-4 text-xs leading-5 text-slate-400">
            Codes expire after five minutes. The server enforces request and
            verification rate limits; try again later if a request is limited.
          </p>
        </section>
      </div>
    </main>
  );
}
