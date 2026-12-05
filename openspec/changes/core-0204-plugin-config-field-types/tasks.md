## 1. Contract

- [x] 1.1 Specify host rendering and JSON scalar preservation for the closed plugin config vocabulary.
- [ ] 1.2 Validate the OpenSpec change strictly.

## 2. Implementation

- [ ] 2.1 Render `flag` as a switch, `number` as a numeric input, `date` as a date input, and `url`/`text` as text inputs.
- [ ] 2.2 Submit flags as JSON booleans and numbers as finite JSON numbers; preserve string types.
- [ ] 2.3 Keep required and invalid-number errors in the host surface with accessible status text.

## 3. Verification

- [ ] 3.1 Add web tests for type rendering, scalar conversion, invalid values, and successful save state.
- [ ] 3.2 Add Graph contract tests for the accepted and refused scalar types.
- [ ] 3.3 Run the focused web and Graph tests.

