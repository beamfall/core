# Recover managed libraries across data roots

CORE-4932 and CORE-4933. A snapshot can reinstate temporary privileges and
an encrypted catalog can retain absolute references to a disconnected host.
Reset temporary access during verified staging. Rebind managed ingest objects
inside the authenticated catalog before registration. Keep referenced media
outside the backup envelope and preserve separately mounted sources.
