import { type ClassValue, clsx } from "clsx";
import { extendTailwindMerge } from "tailwind-merge";

// `text-dense` is a custom font-size step (styles/global.css); without this tailwind-merge reads it
// as a colour and drops it next to a text colour class.
const twMerge = extendTailwindMerge({
  extend: { classGroups: { "font-size": [{ text: ["dense"] }] } },
});

/** shadcn/ui class-merge helper. */
export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}
