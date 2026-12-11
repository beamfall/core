# Audiobook library issue review

CORE-3650 adds a Library Health view in the web Console so operators can find missing covers, unmatched books, scan refusals and suspected split books and open the relevant fix in one step.

Core exposes a paginated, admin-session-only issue query scoped to the requested plugin and the caller's visible Libraries. The Console selects the audiobook plugin and uses existing item tools and the Unmatched inbox.
