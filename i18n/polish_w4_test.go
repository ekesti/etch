package i18n

import (
	"math"
	"strings"
	"testing"
)

// TestSYS24Float64ToInt64BoundaryOverflow verifies SYS-24:
// math.Ldexp(1, 63) (2^63, which equals float64(math.MaxInt64)) must NOT
// overflow int64(abs) into negative MinInt64 in FormatRelativeTime or
// PluralCategory, and PluralCategoryInt(loc, math.MinInt) must not overflow.
func TestSYS24Float64ToInt64BoundaryOverflow(t *testing.T) {
	boundary := math.Ldexp(1, 63) // 9223372036854775808.0
	got := FormatRelativeTime("en", boundary, RelativeSecond, RelativeTimeOptions{})
	if strings.Contains(got, "-") {
		t.Fatalf("FormatRelativeTime(2^63) overflowed to negative: %q", got)
	}
	if !strings.HasPrefix(got, "in ") {
		t.Fatalf("FormatRelativeTime(+2^63) = %q, want future prefix \"in \"", got)
	}

	if cat := PluralCategory("en", boundary); cat != PluralOther {
		t.Fatalf("PluralCategory(\"en\", 2^63) = %v, want PluralOther", cat)
	}
	if cat := PluralCategory("ru", boundary); cat != PluralOther {
		t.Fatalf("PluralCategory(\"ru\", 2^63) = %v, want PluralOther", cat)
	}
	// math.MinInt on 64-bit is -9223372036854775808 (mod10 == 8 -> PluralMany in ru).
	if cat := PluralCategoryInt("ru", math.MinInt); cat != PluralMany {
		t.Fatalf("PluralCategoryInt(\"ru\", math.MinInt) = %v, want PluralMany", cat)
	}
}
