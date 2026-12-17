# Install the official catalog together

CORE-4712 and CORE-4713. Older SDKs reject a whole signed catalog when they
encounter a newly recognized ID. Serve an expanded schema 2 index alongside
the original. Use the SDK release that recognizes both IDs. Preserve the
original endpoint for existing binaries and the URL contract for custom servers.

The shipped set already shares entity names. Permit matching archetypes across
trusted first-party registry bundles while retaining strict boundaries for
other sources, executable owners, extension graphs and incompatible packages.
This does not change stored keys or transform signed declarations.
