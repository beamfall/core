import type { Plugin } from "vite";

type Catalog = Readonly<Record<string, string>>;
const PACKED_CATALOG_ID = "\0beamfall:locale-catalogs";

export function renderPackedCatalogs(catalogs: Readonly<Record<string, Catalog>>, source: Catalog) {
  // Store each message key once across all locales. Keep source order and
  // include any extra keys so the packed tables faithfully match their inputs.
  const keys = new Set(Object.keys(source));
  for (const table of Object.values(catalogs)) {
    for (const key of Object.keys(table)) keys.add(key);
  }
  const columns = [...keys];
  const declarations = Object.entries(catalogs).map(([tag, table], index) => {
    const rows = columns.map((key) => (Object.hasOwn(table, key) ? table[key] : null));
    return `const catalog${index} = unpack(${JSON.stringify(rows)});
export { catalog${index} as ${JSON.stringify(tag)} };`;
  });

  return `const keys = ${JSON.stringify(columns)};
function unpack(values) {
  const table = Object.create(null);
  for (let i = 0; i < keys.length; i++) {
    if (values[i] !== null) table[keys[i]] = values[i];
  }
  return table;
}
${declarations.join("\n")}`;
}

// Keep the existing synchronous catalog and its offline shell behavior.
// Only the representation inside the production bundle changes.
export function packLocaleCatalogs(): Plugin {
  return {
    name: "beamfall-pack-locale-catalogs",
    apply: "build",
    enforce: "pre",
    resolveId(source, importer) {
      if (source === "./strings/catalog" && importer?.endsWith("/src/strings.ts")) {
        return PACKED_CATALOG_ID;
      }
    },
    async load(id) {
      if (id !== PACKED_CATALOG_ID) return;
      const catalogs = await import("./src/strings/catalog");
      return renderPackedCatalogs(catalogs, catalogs.en);
    },
  };
}
