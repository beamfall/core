# Beamfall Core documentation

Pick the shortest path for what you need. These pages link to the canonical material rather than
restating it.

## Run and operate Core

- [Install Core on your platform](operations/install/README.md)
- [Build and run locally](../README.md#build-and-test)
- [Operations runbook](operations/runbook.md)
- [Connect to a self-hosted relay](operations/relay.md)
- [Restore](operations/restore.md)
- [HLS copy-video peak evidence](operations/hls-copy-peak.md)
- [Deploy](security/runbooks/deploy.md)
- [First-party build catalog in a Core release](release/first-party-builds.md)
- [Signing published contract artifacts](release/contract-artifact-signing.md)
- [Back up and restore](security/runbooks/backup-restore.md)
- [Metrics and alerts](security/runbooks/metrics.md)
- [Incident response](security/runbooks/incident.md)
- [Security policy](../SECURITY.md)
- [Structured provider fetch security boundary](security/provider-fetch.md)

## Integrate with Core

- [Developer API documentation](api/README.md)
- [Home-automation examples](api/home-automation.md)
- [Request-tool integration](api/request-tools.md)
- [Library Automation Contract](api/library-automation.md)
- [LAN discovery and pairing](api/lan-pairing.md)
- [GraphQL and package architecture](architecture/ARCHITECTURE.md)
- [Plugin SDK and authoring documentation](https://github.com/beamfall/plugin-sdk)
- [Writing a scraper](plugins/writing-a-scraper.md)
- [Test plugin registry](plugins/test-plugin-registry.md)

Generated machine-readable API references live beside the API reference as `llms.txt` and
`llms-full.txt`; human readers should normally start with [`reference.md`](api/reference.md).

## Understand the system

- [Architecture and dependency rules](architecture/ARCHITECTURE.md)
- [Store-normalized Live TV playback](architecture/store-normalized-live-playback.md) (CORE-243
  App Store/Google Play policy)
- [Testing architecture](architecture/TESTING.md)
- [Server text localization](architecture/server-text-localization.md) (who localizes server text)
- [Add a language](architecture/add-a-language.md) (scaffold, translate, verify, ship)
- [Domain-language index](../CONTEXT.md)
- [Glossary](glossary/core-platform-entities.md)
- [Web app flows and sitemap](web/flows/README.md) (Corvint flow documentation)
- [Web responsive matrix](web/responsive-matrix.md) (views, sizes and checks of the responsive sweep)

## Product and interface contracts

- [Design-system contract](design-system.md)
- [Per-surface design contracts](design/)
- [Accessibility contract](design/accessibility-contract.md)
- [Still-watching prompt](still-watching/README.md) (every client)

## Contribute

- [Contribution guide](../CONTRIBUTING.md)
- [Repository rules for coding agents](../AGENTS.md)
- [Testing expectations](architecture/TESTING.md)
- [Verification Claims Register](security/CLAIMS.md)
