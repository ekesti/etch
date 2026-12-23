package i18n

import (
	"math"
	"strings"
)

// Plural is a CLDR cardinal plural category.
type Plural uint8

const (
	PluralOther Plural = iota
	PluralZero
	PluralOne
	PluralTwo
	PluralFew
	PluralMany
)

var pluralNames = [...]string{
	PluralOther: "other",
	PluralZero:  "zero",
	PluralOne:   "one",
	PluralTwo:   "two",
	PluralFew:   "few",
	PluralMany:  "many",
}

// String returns the CLDR keyword ("zero", "one", "two", "few", "many", "other").
func (p Plural) String() string {
	if int(p) < len(pluralNames) {
		return pluralNames[p]
	}
	return "other"
}

// ParsePlural parses a CLDR plural category keyword.
func ParsePlural(s string) (Plural, bool) {
	switch s {
	case "zero":
		return PluralZero, true
	case "one":
		return PluralOne, true
	case "two":
		return PluralTwo, true
	case "few":
		return PluralFew, true
	case "many":
		return PluralMany, true
	case "other":
		return PluralOther, true
	default:
		return PluralOther, false
	}
}

func pluralBase(locale string) string {
	base := locale
	for i := 0; i < len(locale); i++ {
		if locale[i] == '-' || locale[i] == '_' {
			base = locale[:i]
			break
		}
	}
	for i := 0; i < len(base); i++ {
		if base[i] < 'a' || base[i] > 'z' {
			return strings.ToLower(base)
		}
	}
	return base
}

// PluralCategories returns the CLDR cardinal plural categories used by locale
// for integer values, ordered canonical-first.
func PluralCategories(locale string) []Plural {
	if IsPseudo(locale) {
		return []Plural{PluralOne, PluralOther}
	}
	switch pluralBase(locale) {
	case "ja", "zh", "ko", "vi", "th", "id", "ms", "lo", "km", "my", "bo", "dz":
		return []Plural{PluralOther}
	case "ar":
		return []Plural{PluralZero, PluralOne, PluralTwo, PluralFew, PluralMany, PluralOther}
	case "ru", "uk", "be":
		return []Plural{PluralOne, PluralFew, PluralMany, PluralOther}
	case "sr", "hr", "bs":
		return []Plural{PluralOne, PluralFew, PluralOther}
	case "pl":
		return []Plural{PluralOne, PluralFew, PluralMany, PluralOther}
	case "cs", "sk":
		return []Plural{PluralOne, PluralFew, PluralOther}
	case "fr", "pt":
		return []Plural{PluralOne, PluralMany, PluralOther}
	case "es", "it", "ca":
		return []Plural{PluralOne, PluralMany, PluralOther}
	case "he", "iw":
		return []Plural{PluralOne, PluralTwo, PluralOther}
	case "ga":
		return []Plural{PluralOne, PluralTwo, PluralFew, PluralMany, PluralOther}
	case "cy":
		return []Plural{PluralZero, PluralOne, PluralTwo, PluralFew, PluralMany, PluralOther}
	case "lt":
		return []Plural{PluralOne, PluralFew, PluralOther}
	case "lv":
		return []Plural{PluralZero, PluralOne, PluralOther}
	case "ro":
		return []Plural{PluralOne, PluralFew, PluralOther}
	default:
		return []Plural{PluralOne, PluralOther}
	}
}

// PluralCategoryInt returns the CLDR cardinal plural category for integer n in locale.
func PluralCategoryInt(locale string, n int) Plural {
	u := uint(n)
	if n < 0 {
		u = -u
	}
	if IsPseudo(locale) {
		if u == 1 {
			return PluralOne
		}
		return PluralOther
	}
	base := pluralBase(locale)
	switch base {
	case "ja", "zh", "ko", "vi", "th", "id", "ms", "lo", "km", "my", "bo", "dz":
		return PluralOther
	case "fr", "pt":
		if u == 0 || u == 1 {
			return PluralOne
		}
		if u >= 1000000 && u%1000000 == 0 {
			return PluralMany
		}
		return PluralOther
	case "hi", "bn", "fa", "gu", "kn", "mr", "zu":
		if u == 0 || u == 1 {
			return PluralOne
		}
		return PluralOther
	case "ru", "uk":
		mod10, mod100 := u%10, u%100
		if mod10 == 1 && mod100 != 11 {
			return PluralOne
		}
		if mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) {
			return PluralFew
		}
		return PluralMany
	case "sr", "hr", "bs":
		mod10, mod100 := u%10, u%100
		if mod10 == 1 && mod100 != 11 {
			return PluralOne
		}
		if mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) {
			return PluralFew
		}
		return PluralOther
	case "be":
		mod10, mod100 := u%10, u%100
		if mod10 == 1 && mod100 != 11 {
			return PluralOne
		}
		if mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) {
			return PluralFew
		}
		if mod10 == 0 || (mod10 >= 5 && mod10 <= 9) || (mod100 >= 11 && mod100 <= 14) {
			return PluralMany
		}
		return PluralOther
	case "pl":
		if u == 1 {
			return PluralOne
		}
		mod10, mod100 := u%10, u%100
		if mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) {
			return PluralFew
		}
		return PluralMany
	case "cs", "sk":
		if u == 1 {
			return PluralOne
		}
		if u >= 2 && u <= 4 {
			return PluralFew
		}
		return PluralOther
	case "ar":
		if u == 0 {
			return PluralZero
		}
		if u == 1 {
			return PluralOne
		}
		if u == 2 {
			return PluralTwo
		}
		mod100 := u % 100
		if mod100 >= 3 && mod100 <= 10 {
			return PluralFew
		}
		if mod100 >= 11 {
			return PluralMany
		}
		return PluralOther
	case "he", "iw":
		if u == 1 {
			return PluralOne
		}
		if u == 2 {
			return PluralTwo
		}
		return PluralOther
	case "ga":
		if u == 1 {
			return PluralOne
		}
		if u == 2 {
			return PluralTwo
		}
		if u >= 3 && u <= 6 {
			return PluralFew
		}
		if u >= 7 && u <= 10 {
			return PluralMany
		}
		return PluralOther
	case "cy":
		switch u {
		case 0:
			return PluralZero
		case 1:
			return PluralOne
		case 2:
			return PluralTwo
		case 3:
			return PluralFew
		case 6:
			return PluralMany
		default:
			return PluralOther
		}
	case "es", "it", "ca":
		if u == 1 {
			return PluralOne
		}
		if u >= 1000000 && u%1000000 == 0 {
			return PluralMany
		}
		return PluralOther
	case "ro":
		if u == 1 {
			return PluralOne
		}
		if u == 0 || (u%100 >= 1 && u%100 <= 19) {
			return PluralFew
		}
		return PluralOther
	case "lt":
		mod10, mod100 := u%10, u%100
		if mod10 == 1 && (mod100 < 11 || mod100 > 19) {
			return PluralOne
		}
		if mod10 >= 2 && mod10 <= 9 && (mod100 < 11 || mod100 > 19) {
			return PluralFew
		}
		return PluralOther
	case "lv":
		mod10, mod100 := u%10, u%100
		if mod10 == 0 || (mod100 >= 11 && mod100 <= 19) {
			return PluralZero
		}
		if mod10 == 1 && mod100 != 11 {
			return PluralOne
		}
		return PluralOther
	default:
		if u == 1 {
			return PluralOne
		}
		return PluralOther
	}
}

// PluralCategory returns the CLDR cardinal plural category for float64 n in locale.
func PluralCategory(locale string, n float64) Plural {
	abs := math.Abs(n)
	if IsPseudo(locale) {
		if abs == 1 {
			return PluralOne
		}
		return PluralOther
	}
	if abs == math.Trunc(abs) && abs < float64(uint(math.MaxInt)+1) {
		return PluralCategoryInt(locale, int(abs))
	}
	base := pluralBase(locale)
	switch base {
	case "ja", "zh", "ko", "vi", "th", "id", "ms":
		return PluralOther
	case "fr", "pt":
		if abs < 2 {
			return PluralOne
		}
		return PluralOther
	}
	return PluralOther
}
