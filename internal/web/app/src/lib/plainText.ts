// The markup feeds and metadata providers put in descriptions. Only these names
// count as tags, with name=value or known bare attributes, so prose such as "a <b and c> d" or "<3" is left as written.
const TAG =
  /<\/?(?:a|abbr|b|big|blockquote|br|center|cite|code|del|div|dd|dl|dt|em|figcaption|figure|font|footer|h[1-6]|header|hr|i|iframe|img|ins|li|mark|ol|p|picture|pre|q|s|section|small|source|span|strike|strong|sub|sup|table|tbody|td|tfoot|th|thead|tr|tt|u|ul|video)(?:\s+(?:[a-z][\w:-]*\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'>]+)|(?:allowfullscreen|async|autoplay|controls|defer|hidden|loop|muted|nowrap|playsinline|reversed)(?=[\s/>])))*\s*\/?>/gi;
const HIDDEN = /<(script|style)\b[^>]*>[\s\S]*?<\/\1\s*>/gi;
const COMMENT = /<!--[\s\S]*?-->/g;
const ENTITY = /&(?:#\d{1,7}|#x[\da-f]{1,6}|[a-z][\da-z]{1,30});/gi;
const PARAGRAPH = /^<\/?(?:blockquote|center|div|dl|figure|h[1-6]|hr|ol|p|pre|section|table|ul)\b/i;
const LINE = /^<(?:br|\/?(?:dd|dt|li|tr))\b/i;
const CELL = /^<\/?t[dh]\b/i;
// Two or more blank lines in a row; feeds often pad paragraphs this way.
const BLANK_LINES = /\n(?:[^\S\n]*\n){2,}/g;

function separator(tag: string): string {
  if (PARAGRAPH.test(tag)) return "\n\n";
  if (LINE.test(tag)) return "\n";
  return CELL.test(tag) ? " " : "";
}

let parser: DOMParser | undefined;

// A parsed document is inert, and ENTITY only ever passes one character
// reference, so nothing in the text can load or run. The leading letter keeps
// the parser from dropping references to white space.
function decodeEntity(entity: string): string {
  parser ??= new DOMParser();
  return (parser.parseFromString(`x${entity}`, "text/html").body.textContent ?? "").slice(1);
}

/**
 * A description as plain text. Podcast feeds and some metadata providers send
 * HTML; its tags are dropped, blocks become paragraph breaks and character
 * references are decoded. Text without markup only has its extra blank lines
 * dropped. The result is for React text nodes and is never safe to use as HTML.
 */
export function plainText(value: string): string {
  if (!/[<&]/.test(value)) return value.replace(BLANK_LINES, "\n\n");
  const stripped = value.replace(COMMENT, "").replace(HIDDEN, "");
  const markup = stripped.search(TAG) >= 0;
  const text = (
    markup
      ? stripped
          // Source line breaks inside HTML are only spaces.
          .replace(/\s+/g, " ")
          .replace(TAG, separator)
      : stripped
  ).replace(ENTITY, decodeEntity);
  if (!markup) return text.replace(BLANK_LINES, "\n\n");
  return text
    .replace(/\u00a0/g, " ")
    .replace(/ *\n */g, "\n")
    .replace(/\n{3,}/g, "\n\n")
    .replace(/ {2,}/g, " ")
    .trim();
}

/** A description on one line, for cards and rows. */
export function plainTextLine(value: string): string {
  const text = plainText(value);
  return text === value ? value : text.replace(/\s+/g, " ").trim();
}
