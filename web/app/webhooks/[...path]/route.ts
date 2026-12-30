import { NextRequest } from "next/server";
import { proxyToAPI } from "@/lib/proxy";

type Ctx = { params: Promise<{ path: string[] }> };

async function handle(req: NextRequest, ctx: Ctx) {
  const { path } = await ctx.params;
  return proxyToAPI(req, "/webhooks/" + path.join("/"), { skipBrowserOriginCheck: true });
}

export const POST = handle;
