import { getCollection } from "astro:content";
import type { APIRoute } from "astro";
import { SECTIONS } from "../config/navigation";
import { renderLlmsIndex } from "../lib/markdown";

export const GET: APIRoute = async () => {
  const docs = await getCollection("docs");
  const body = renderLlmsIndex(docs, SECTIONS);
  return new Response(body, {
    headers: {
      "Content-Type": "text/plain; charset=utf-8",
    },
  });
};
