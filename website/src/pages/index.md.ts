import { getEntry } from "astro:content";
import type { APIRoute } from "astro";
import { renderDocMarkdown } from "../lib/markdown";

export const GET: APIRoute = async () => {
  const entry = await getEntry("docs", "index");
  if (!entry) {
    return new Response("Not found\n", { status: 404 });
  }
  return new Response(renderDocMarkdown(entry), {
    headers: {
      "Content-Type": "text/markdown; charset=utf-8",
    },
  });
};
