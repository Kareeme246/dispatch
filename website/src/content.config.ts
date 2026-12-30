import { defineCollection } from "astro:content";
import { docsLoader } from "@astrojs/starlight/loaders";
import { docsSchema } from "@astrojs/starlight/schema";
import { z } from "astro/zod";

export const collections = {
  docs: defineCollection({
    loader: docsLoader(),
    schema: docsSchema({
      extend: z.object({
        section: z
          .enum([
            "getting-started",
            "concepts",
            "guide",
            "servers",
            "sandboxes",
            "automate",
            "reference",
          ])
          .default("getting-started"),
        status: z.enum(["stable", "beta", "experimental"]).default("stable"),
      }),
    }),
  }),
};
