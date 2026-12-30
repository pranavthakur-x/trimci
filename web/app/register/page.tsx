import { AuthView } from "@/components/AuthView";
import type { Metadata } from "next";
import "../auth-pages.css";

export const metadata: Metadata = {
  title: "Create account — TrimCI",
  description: "Create a TrimCI workspace and connect GitHub to audit workflows and measure CI savings.",
};

export default function RegisterPage() {
  return <AuthView mode="register" />;
}
