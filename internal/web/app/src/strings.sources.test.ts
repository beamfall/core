import { readdirSync, readFileSync } from "node:fs";
import { basename, resolve } from "node:path";
import {
  isComputedPropertyName,
  isIdentifier,
  isNoSubstitutionTemplateLiteral,
  isObjectLiteralExpression,
  isPropertyAssignment,
  isStringLiteral,
  type Node,
  type SourceFile,
} from "typescript/ast";
import { API } from "typescript/sync";
import { afterAll, describe, expect, it } from "vitest";

// TypeScript 7 has no in-process compiler API: parsing goes through one native API session,
// shared by every test here and closed after the file.
let api: API | undefined;
afterAll(() => {
  api?.close();
  api = undefined;
});

function parseSource<T>(file: string, text: string, read: (source: SourceFile) => T): T {
  api ??= new API({ cwd: process.cwd() });
  const retained = api.createSourceFile(file, text);
  try {
    return read(retained.sourceFile);
  } finally {
    retained.dispose();
  }
}

function isStringLiteralLike(node: Node) {
  return isStringLiteral(node) || isNoSubstitutionTemplateLiteral(node);
}

function findDuplicateStringKeys(shards: Iterable<readonly [string, string]>): string[] {
  const owners = new Map<string, string>();
  const duplicates: string[] = [];

  for (const [file, text] of shards) {
    const keys = new Set<string>();
    // A locale object can spread another shard. Only its explicit properties define keys.
    function visit(node: Node): undefined {
      if (isPropertyAssignment(node) && isPropertyAssignment(node.parent.parent)) {
        const { name } = node;
        if (isIdentifier(name) || isStringLiteral(name)) {
          keys.add(name.text);
        } else if (isComputedPropertyName(name) && isStringLiteralLike(name.expression)) {
          keys.add(name.expression.text);
        }
      }
      node.forEachChild(visit);
    }
    parseSource(file, text, visit);

    const shard = basename(file);
    for (const key of keys) {
      const owner = owners.get(key);
      if (owner) {
        duplicates.push(`${key}: ${owner} and ${shard}`);
      } else {
        owners.set(key, shard);
      }
    }
  }
  return duplicates;
}

function findBritishEnglishSpellings(shards: Iterable<readonly [string, string]>): string[] {
  const spellingPairs: ReadonlyArray<readonly [RegExp, string, string]> = [
    [/\bfavourit\w*/i, "favourite", "favorite"],
    [/\bcolour\w*/i, "colour", "color"],
    [/\bcatalogue\w*/i, "catalogue", "catalog"],
    [/\bvisualis(?:e|er)\w*/i, "visualise/visualiser", "visualize/visualizer"],
    [/\borganis\w*/i, "organise", "organize"],
    [/\bcustomis\w*/i, "customise", "customize"],
    [/\bpersonalis\w*/i, "personalise", "personalize"],
    [/\banalys(?:e|ed|es|ing)\b/i, "analyse", "analyze"],
    [/\bbehaviour\w*/i, "behaviour", "behavior"],
    [/\bcentre\w*/i, "centre", "center"],
    [/\blicenc\w*/i, "licence", "license"],
  ];
  const violations: string[] = [];

  for (const [file, text] of shards) {
    const shard = basename(file);
    function visit(source: SourceFile, node: Node): undefined {
      if (
        isPropertyAssignment(node) &&
        ((isIdentifier(node.name) && node.name.text === "en") ||
          (isStringLiteral(node.name) && node.name.text === "en")) &&
        isObjectLiteralExpression(node.initializer)
      ) {
        for (const prop of node.initializer.properties) {
          if (isPropertyAssignment(prop) && isStringLiteralLike(prop.initializer)) {
            const key =
              isIdentifier(prop.name) || isStringLiteral(prop.name)
                ? prop.name.text
                : prop.name.getText(source);
            const value = prop.initializer.text;
            for (const [pattern, british, american] of spellingPairs) {
              const match = pattern.exec(value);
              if (match) {
                violations.push(
                  `${shard}:${key} contains "${match[0]}" (${british} -> ${american})`,
                );
              }
            }
          }
        }
        return;
      }
      node.forEachChild((child) => visit(source, child));
    }
    parseSource(file, text, (source) => visit(source, source));
  }
  return violations;
}

describe("localized string sources", () => {
  const sourceDirectory = resolve(process.cwd(), "src");
  const shardDirectory = resolve(sourceDirectory, "strings");
  const shardFiles = readdirSync(shardDirectory, { withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith(".ts") && entry.name !== "catalog.ts")
    .map((entry) => resolve(shardDirectory, entry.name));
  const sourceFiles = [
    resolve(sourceDirectory, "strings.ts"),
    resolve(sourceDirectory, "strings.test.ts"),
    resolve(sourceDirectory, "strings.sources.test.ts"),
    resolve(shardDirectory, "catalog.ts"),
    ...shardFiles,
  ];

  it("defines each string key in only one shard", () => {
    const shards = shardFiles.map((file) => [file, readFileSync(file, "utf8")] as const);
    expect(findDuplicateStringKeys(shards)).toEqual([]);
  });

  it.each(['["transcodeAutomatic"]', "[`transcodeAutomatic`]"])(
    "detects a duplicate across shards with a computed key %s",
    (key) => {
      const settingsHelp = resolve(shardDirectory, "settings-help.ts");
      const sessionsUpdates = resolve(shardDirectory, "sessions-updates.ts");
      const sessionsSource = readFileSync(sessionsUpdates, "utf8");
      const withDuplicate = sessionsSource.replace(/en: \{/, `en: { ${key}: "Automatic",`);
      expect(withDuplicate).not.toEqual(sessionsSource);
      expect(
        findDuplicateStringKeys([
          [settingsHelp, readFileSync(settingsHelp, "utf8")],
          [sessionsUpdates, withDuplicate],
        ]),
      ).toEqual(["transcodeAutomatic: settings-help.ts and sessions-updates.ts"]);
    },
  );

  it("uses American spelling consistently in English string values", () => {
    const shards = shardFiles.map((file) => [file, readFileSync(file, "utf8")] as const);
    expect(findBritishEnglishSpellings(shards)).toEqual([]);
  });

  it("keeps every authored registry source within 20 KB and 600 lines", () => {
    for (const file of sourceFiles) {
      const source = readFileSync(file, "utf8");

      expect(Buffer.byteLength(source), `${file} byte size`).toBeLessThanOrEqual(20_000);
      expect(source.split("\n").length, `${file} line count`).toBeLessThanOrEqual(600);
    }
  });
});
