## 1. Server

- [x] 1.1 `libencrypt.OperationCipher.EncryptFile` seals a file under the candidate key
- [x] 1.2 Unseal calls an artwork sealer before derivative reconciliation; failures unwind registration
- [x] 1.3 Artwork service seals slot and upload originals in place, resumes, and purges plaintext
- [x] 1.4 Encrypted reads serve the sealed original; key rotation rewraps sealed artwork

## 2. Tests

- [x] 2.1 Seal, resume and purge unit test in `internal/artwork`
- [x] 2.2 Encrypt-transition test with an applied upload, including an interrupted seal, in `internal/app`
