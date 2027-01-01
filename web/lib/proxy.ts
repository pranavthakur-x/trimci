import { NextRequest, NextResponse } from "next/server";

const API = process.env.TRIMCI_API_URL || "http://127.0.0.1:8080";

// A catch-all segment must not escape its assigned upstream prefix after URL normalization.
export function validProxySegments(path: string[]): boolean {
  return (
    path.length > 0 &&
    path.length <= 20 &&
    path.every(
      (part) =>
        part !== "." && part !== ".." && /^[A-Za-z0-9_.~-]{1,200}$/.test(part),
    )
  );
}

export async function proxyToAPI(
  req: NextRequest,
  destPath: string,
  opts?: { skipBrowserOriginCheck?: boolean },
) {
  if (!opts?.skipBrowserOriginCheck && !["GET", "HEAD"].includes(req.method)) {
    const origin = req.headers.get("origin");
    const site = req.headers.get("sec-fetch-site");
    if (
      (site && site !== "same-origin" && site !== "none") ||
      (origin &&
        new URL(req.url).protocol + "//" + req.headers.get("host") !== origin)
    ) {
      return NextResponse.json(
        { message: "Cross-origin request rejected." },
        { status: 403 },
      );
    }
  }
  const target = new URL(destPath + req.nextUrl.search, API);
  const headers = new Headers();
  const cookie = req.headers.get("cookie");
  if (cookie) headers.set("cookie", cookie);
  const contentType = req.headers.get("content-type");
  if (contentType) headers.set("content-type", contentType);

  // Forward original browser host & scheme so OAuth / GitHub App redirects resolve accurately.
  const host = req.headers.get("x-forwarded-host") || req.headers.get("host");
  if (host) headers.set("x-forwarded-host", host);
  const proto =
    req.headers.get("x-forwarded-proto") ||
    req.nextUrl.protocol.replace(":", "");
  if (proto) headers.set("x-forwarded-proto", proto);

  // Preserve webhook signature headers when proxying external GitHub / Stripe deliveries.
  for (const whHeader of [
    "x-hub-signature-256",
    "x-github-delivery",
    "x-github-event",
    "stripe-signature",
    "idempotency-key",
    "if-match",
  ]) {
    const val = req.headers.get(whHeader);
    if (val) headers.set(whHeader, val);
  }

  headers.set("origin", API);
  headers.set("sec-fetch-site", "same-origin");

  const init: RequestInit = {
    method: req.method,
    headers,
    redirect: "manual",
  };
  if (req.method !== "GET" && req.method !== "HEAD") {
    init.body = await req.arrayBuffer();
  }

  let upstream: Response;
  try {
    upstream = await fetch(target, init);
  } catch {
    return NextResponse.json(
      {
        error_code: "upstream_unavailable",
        message: `TrimCI API is not reachable at ${API}. Run 'make dev' from the repo root (or start './bin/trimci-server').`,
      },
      { status: 503 },
    );
  }
  const response = new NextResponse(upstream.body, { status: upstream.status });
  upstream.headers.forEach((value, key) => {
    const lower = key.toLowerCase();
    if (
      lower === "set-cookie" ||
      lower === "transfer-encoding" ||
      lower === "content-encoding"
    )
      return;
    response.headers.set(key, value);
  });
  const cookies =
    typeof upstream.headers.getSetCookie === "function"
      ? upstream.headers.getSetCookie()
      : [];
  for (const cookieValue of cookies) {
    response.headers.append("set-cookie", cookieValue);
  }
  return response;
}
