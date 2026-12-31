import { NextRequest } from "next/server";
import { validProxySegments, proxyToAPI } from "@/lib/proxy";

type Ctx = { params: Promise<{ path: string[] }> };

async function handle(req: NextRequest, ctx: Ctx) {
  const { path } = await ctx.params;
  if (!validProxySegments(path))
    return new Response("Not found", { status: 404 });
  return proxyToAPI(req, "/api/" + path.join("/"));
}

export const GET = handle;
export const POST = handle;
export const PUT = handle;
export const PATCH = handle;
export const DELETE = handle;
