import { describe, expect, it } from "vitest";
import { plainText, plainTextLine } from "./plainText";

describe("plainText", () => {
  it("turns feed markup into paragraphs", () => {
    expect(
      plainText(
        '<p>First <u>line</u>.<br/>Second\nline.</p>\n<p>See <a href="https://example.com/?a=1&amp;b=2">notes</a>.</p>',
      ),
    ).toBe("First line.\nSecond line.\n\nSee notes.");
  });

  it("keeps list items on their own lines", () => {
    expect(plainText("<ul><li>One</li><li>Two</li></ul>")).toBe("One\n\nTwo");
  });

  it("keeps table cells apart", () => {
    expect(
      plainText(
        "<table><tr><th>Episode</th><td>12</td></tr><tr><th>Host</th><td>Ann</td></tr></table>",
      ),
    ).toBe("Episode 12\n\nHost Ann");
  });

  it("decodes character references without markup", () => {
    expect(plainText("Tom &amp; Jerry&#39;s caf&eacute;")).toBe("Tom & Jerry's café");
  });

  it("keeps white space and unknown references", () => {
    expect(plainText("One&#10;Two&#32;three")).toBe("One\nTwo three");
    expect(plainText("Fish &chips; peas")).toBe("Fish &chips; peas");
  });

  it("decodes once, so escaped markup stays visible text", () => {
    expect(plainText("Use &lt;b&gt; and &amp;lt;")).toBe("Use <b> and &lt;");
  });

  it("drops scripts, styles and comments with their content", () => {
    expect(plainText("<p>Hi<script>alert(1)</script><style>p{}</style><!-- x --></p>")).toBe("Hi");
  });

  it("drops tags with bare attributes", () => {
    expect(
      plainText('<p>Watch</p><iframe src="https://example.com/v" allowfullscreen></iframe>'),
    ).toBe("Watch");
    expect(plainText("<p>Hi <video controls muted></video>there</p>")).toBe("Hi there");
  });

  it("leaves plain prose untouched", () => {
    for (const text of ["I <3 this", "a <b and c> d", "R&B; soul", "One\n\n  Two"]) {
      expect(plainText(text)).toBe(text);
    }
  });

  it("keeps one blank line between padded paragraphs", () => {
    expect(plainText("One\n\n\n\nTwo")).toBe("One\n\nTwo");
    expect(plainText("Q&A\r\n \r\n\r\nTwo")).toBe("Q&A\r\n\nTwo");
  });

  it("gives one line for cards", () => {
    expect(plainTextLine("<p>One</p><p>Two</p>")).toBe("One Two");
    expect(plainTextLine("One\nTwo\n\nThree")).toBe("One Two Three");
  });
});
