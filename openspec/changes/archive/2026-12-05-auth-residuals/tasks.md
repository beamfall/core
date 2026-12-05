## 1. Admin Session on ownership transfer

- [x] 1.1 `Store.SetProfileOwner` clears the Admin Session window of every session not bound to the new owner, in the designation transaction
- [x] 1.2 Test: the outgoing owner's sessions lose their window; the new owner's session keeps its own

## 2. Setup throttle

- [x] 2.1 Key the setup throttle on the request source only; requests without a source share one unknown-source lane
- [x] 2.2 Test: wrong tokens from one source do not throttle a correct token from another source

## 3. Demo enrollment

- [x] 3.1 Apply the remote-enrollment gate to demo-grant enrollment
- [x] 3.2 Test: off-LAN demo enrollment is refused when remote enrollment is disabled, accepted when enabled

## 4. Verify and close

- [x] 4.1 Run `go test -race ./internal/store/ ./internal/pairing/ -run 'Owner|Setup|Demo'`
- [x] 4.2 Run `make gate`
- [x] 4.3 Archive `auth-residuals` after the landed behavior was verified on main
