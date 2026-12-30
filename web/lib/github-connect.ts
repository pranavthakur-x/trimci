import { api } from "./api";
import type { GitHubManifestResponse, Session } from "./types";

/**
 * Initiates a 1-click GitHub connection:
 * - If the TrimCI GitHub App / OAuth is already configured, navigates straight to GitHub OAuth / Install.
 * - If running fresh with zero environment secrets, transparently creates & installs the GitHub App
 *   via GitHub's official App Manifest flow — zero copy-pasting of client IDs, secrets, or keys.
 */
export async function startGitHubConnect(
  session: Session,
  intent: "login" | "install" = "login",
  org?: string,
): Promise<void> {
  if (session.oauth_required) {
    const dest = intent === "install" ? "/auth/github?intent=install" : "/auth/github";
    window.location.assign(dest);
    return;
  }

  const res = await api<GitHubManifestResponse>("/api/v1/github/manifest", {
    method: "POST",
    body: JSON.stringify(org ? { org } : {}),
  });

  if (res.already_configured && res.redirect_url) {
    window.location.assign(res.redirect_url);
    return;
  }
  if (!res.action_url || !res.manifest) {
    throw new Error("Could not prepare GitHub connection.");
  }

  const form = document.createElement("form");
  form.method = "POST";
  form.action = res.action_url;
  form.style.display = "none";

  const input = document.createElement("input");
  input.type = "hidden";
  input.name = "manifest";
  input.value = res.manifest;
  form.appendChild(input);

  document.body.appendChild(form);
  form.submit();
}
