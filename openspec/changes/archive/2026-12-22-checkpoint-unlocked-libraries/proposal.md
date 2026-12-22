# Checkpoint open encrypted libraries during shutdown

CORE-4937 follows CORE-4933. Closing the server with an unlocked catalog
leaves plaintext working files and loses the automatic path to the latest
committed metadata. Use the authorized seal operation after worker drain
before store close. Quarantine stays mandatory after interrupted writes.
