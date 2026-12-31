import type { Session } from "./types";

export async function startGitHubConnect(
  session: Session,
  intent: "login" | "install" = "login",
): Promise<void> {
  if (!session.github_configured)
    throw new Error(
      "GitHub sign-in is unavailable. Please contact your administrator.",
    );
  if (intent === "install" && !session.github_app_configured)
    throw new Error(
      "The GitHub App is not configured. Please contact your administrator.",
    );
  window.location.assign(
    intent === "install" ? "/auth/github?intent=install" : "/auth/github",
  );
}
