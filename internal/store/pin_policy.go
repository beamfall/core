package store

import "unicode"

const invalidEnrollmentPIN = ValidationError("use at least 4 letters or digits. A PIN cannot be one repeated character or a run of consecutive digits")

// validateEnrollmentPIN applies only to new PINs. Verification must continue
// to accept credentials enrolled under earlier rules.
func validateEnrollmentPIN(pin string) error {
	characters := []rune(pin)
	if len(characters) < 4 {
		return invalidEnrollmentPIN
	}
	repeated := true
	for _, character := range characters {
		if !unicode.IsLetter(character) && !unicode.IsDigit(character) {
			return invalidEnrollmentPIN
		}
		repeated = repeated && character == characters[0]
	}
	if repeated || consecutivePINDigits(characters) {
		return invalidEnrollmentPIN
	}
	return nil
}

func consecutivePINDigits(characters []rune) bool {
	first, previous := pinDigitValue(characters[0]), pinDigitValue(characters[1])
	step := previous - first
	if first < 0 || previous < 0 || (step != 1 && step != -1) {
		return false
	}
	for _, character := range characters[2:] {
		current := pinDigitValue(character)
		if current < 0 || current-previous != step {
			return false
		}
		previous = current
	}
	return true
}

// Unicode decimal digits are encoded in contiguous blocks of ten, some adjacent.
func pinDigitValue(character rune) int {
	if !unicode.IsDigit(character) {
		return -1
	}
	start := character
	for unicode.IsDigit(start - 1) {
		start--
	}
	return int(character-start) % 10
}
