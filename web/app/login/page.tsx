import { AuthView } from "@/components/AuthView";
import type { Metadata } from "next";
import "../auth-pages.css";

export const metadata: Metadata = {
  title: "Sign in — TrimCI",
  description: "Sign in to TrimCI to review workflows, open draft fixes, and track GitHub Actions savings.",
};

export default function LoginPage() {
  return <AuthView mode="login" />;
}
