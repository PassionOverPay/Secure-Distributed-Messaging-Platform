import { MessageCircle } from "lucide-react";
import { Route, Routes } from "react-router-dom";
import { ConversationPage } from "../features/conversations/ConversationPage";
import { AuthPage } from "../features/auth/AuthPage";
import { useAuth } from "../features/auth/AuthProvider";

function NotFound() {
  return (
    <main className="grid min-h-dvh place-items-center bg-[#f5f7f4] px-6 text-center">
      <div>
        <div className="mx-auto grid size-14 place-items-center rounded-2xl bg-emerald-700 text-white">
          <MessageCircle aria-hidden="true" size={25} />
        </div>
        <h1 className="mt-5 text-xl font-semibold text-slate-900">
          This page is not here
        </h1>
        <a
          className="mt-2 inline-block text-sm font-medium text-emerald-800 hover:underline"
          href="/"
        >
          Return to conversations
        </a>
      </div>
    </main>
  );
}

export default function App() {
  return (
    <Routes>
      <Route element={<HomePage />} path="/" />
      <Route element={<NotFound />} path="*" />
    </Routes>
  );
}

function HomePage() {
  const { status } = useAuth();

  if (status === "loading") {
    return (
      <main className="grid min-h-dvh place-items-center bg-[#f2f5f1] text-sm text-slate-500">
        Restoring your session...
      </main>
    );
  }

  return status === "authenticated" ? <ConversationPage /> : <AuthPage />;
}
