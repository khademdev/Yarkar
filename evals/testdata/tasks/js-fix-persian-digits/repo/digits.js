// toPersianDigits converts ASCII digits to Persian digits.
function toPersianDigits(value) {
  return String(value).replace(/\d/, (d) => String.fromCharCode(0x06f0 + Number(d)));
}

module.exports = { toPersianDigits };
