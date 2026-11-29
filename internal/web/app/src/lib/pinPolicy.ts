const nonAlphanumeric = /[^\p{Letter}\p{Decimal_Number}]/u;
const decimalDigit = /\p{Decimal_Number}/u;

// Keep enrollment in sync with internal/store/pin_policy.go.
export function isValidEnrollmentPin(pin: string): boolean {
  const characters = [...pin];
  if (characters.length < 4 || nonAlphanumeric.test(pin)) return false;
  if (characters.every((character) => character === characters[0])) return false;

  const digits = characters.map(digitValue);
  const step = digits[1] - digits[0];
  const consecutive =
    (step === 1 || step === -1) &&
    digits.every(
      (digit, index) => digit >= 0 && (index === 0 || digit - digits[index - 1] === step),
    );
  return !consecutive;
}

function digitValue(character: string): number {
  if (!decimalDigit.test(character)) return -1;
  const codePoint = character.codePointAt(0) ?? 0;
  // Unicode decimal digits are encoded in contiguous blocks of ten, some adjacent.
  let start = codePoint;
  while (decimalDigit.test(String.fromCodePoint(start - 1))) start--;
  return (codePoint - start) % 10;
}
