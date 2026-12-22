# Require hybrid wrapping for new encrypted library backup sets

CORE-4784. Prevent the server from silently issuing a classical-only Backup Set
for an encrypted Library when a legacy recipient is installed. The operator must
upgrade that recipient with the matching Backup Key. Keep historical reads.
