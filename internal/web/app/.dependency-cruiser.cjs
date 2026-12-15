/** @type {import('dependency-cruiser').IConfiguration} */
module.exports = {
  forbidden: [
    {
      name: "tier1-ui-no-upper-layers",
      comment:
        "Tier 1 (components/ui) primitives must not depend on layout, chrome, domain (beamfall/assign), or areas.",
      severity: "error",
      from: {
        path: "^src/components/ui/",
        pathNot: "\\.(?:test|spec|stories)\\.[jt]sx?$",
      },
      to: {
        path: "^src/(?:components/(?:layout|chrome|beamfall|assign)|areas)/",
      },
    },
    {
      name: "tier2-layout-no-areas-or-chrome",
      comment: "Tier 2 (components/layout) shells must not depend on chrome or route areas.",
      severity: "error",
      from: {
        path: "^src/components/layout/",
        pathNot: "\\.(?:test|spec|stories)\\.[jt]sx?$",
      },
      to: {
        path: "^src/(?:components/chrome|areas)/",
      },
    },
    {
      name: "tier3-chrome-no-areas",
      comment:
        "Tier 3 (components/chrome) shell components should not import Tier 4 area modules directly.",
      severity: "warn",
      from: {
        path: "^src/components/chrome/",
        pathNot: "\\.(?:test|spec|stories)\\.[jt]sx?$",
      },
      to: {
        path: "^src/areas/",
      },
    },
    {
      name: "no-circular-in-ui-or-layout",
      comment: "Keep Tier 1 (components/ui) and Tier 2 (components/layout) acyclic.",
      severity: "error",
      from: {
        path: "^src/components/(?:ui|layout)/",
        pathNot: "\\.(?:test|spec|stories)\\.[jt]sx?$",
      },
      to: {
        circular: true,
      },
    },
  ],
  options: {
    doNotFollow: {
      path: "node_modules",
    },
    tsPreCompilationDeps: true,
    tsConfig: {
      fileName: "tsconfig.app.json",
    },
    enhancedResolveOptions: {
      exportsFields: ["exports"],
      conditionNames: ["import", "require", "node", "default", "types"],
      mainFields: ["module", "main", "types", "typings"],
    },
    reporterOptions: {
      dot: {
        collapsePattern: "node_modules/(?:@[^/]+/[^/]+|[^/]+)",
      },
    },
  },
};
