import { getCollection } from "astro:content";
import type { APIRoute, GetStaticPaths } from "astro";
import { renderDocMarkdown } from "../lib/markdown";

export const getStaticPaths: GetStaticPaths = async () => {
  const docs = await getCollection("docs");
  return docs
    .filter((entry) => entry.id !== "index")
    .map((entry) => ({
      params: { slug: entry.id },
      props: { entry },
    }));
};

export const GET: APIRoute = ({ props }) => {
  const body = renderDocMarkdown(props.entry);
  return new Response(body, {
    headers: {
      "Content-Type": "text/markdown; charset=utf-8",
    },
  });
};
