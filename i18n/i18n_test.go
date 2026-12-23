package i18n

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/host"
	syslocale "ekesti.dev/etch/sys/locale"
)

func TestNormalizeBaseDirectionAutonymAndMatch(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"":              "",
		"C":             "",
		"POSIX":         "",
		"  en_us.UTF-8": "en-US",
		"iw":            "he",
		"in_id":         "id-ID",
		"zh_hans_cn":    "zh-Hans-CN",
		"en-xa":         "en-XA",
		"ar-xb":         "ar-XB",
		"123":           "",
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Base("zh-Hant-TW"); got != "zh" {
		t.Errorf("Base(zh-Hant-TW) = %q, want zh", got)
	}
	if !IsRTL("ar") || !IsRTL("he-IL") || !IsRTL("ar-XB") || Direction("ar-XB") != DirRTL {
		t.Error("expected RTL locales to report DirRTL")
	}
	if IsRTL("en-US") || IsRTL("ja") || IsRTL("zh-Hans") || Direction("en") != DirLTR {
		t.Error("expected LTR locales to report DirLTR")
	}
	if got := Match([]string{"zh-TW", "en-US"}, []string{"en", "zh-Hans", "zh-Hant"}); got != "zh-Hant" {
		t.Errorf("Match(zh-TW) = %q, want zh-Hant", got)
	}
	if got := Match([]string{"zh-CN"}, []string{"en", "zh-Hans", "zh-Hant"}); got != "zh-Hans" {
		t.Errorf("Match(zh-CN) = %q, want zh-Hans", got)
	}
	supported := []string{"en", "ja", "zh-Hans", "zh-Hant"}
	if ResolveIndex("zh-Hant-HK", supported) != 3 {
		t.Errorf("ResolveIndex(zh-Hant-HK) = %d, want 3", ResolveIndex("zh-Hant-HK", supported))
	}
	if ResolveIndex("en-XA", supported) != 0 {
		t.Errorf("ResolveIndex(en-XA) = %d, want 0", ResolveIndex("en-XA", supported))
	}
	if Autonym("ja") != "日本語" || Autonym("zh-Hans") != "简体中文" || Autonym("zh-Hant") != "繁體中文" || Autonym("en") != "English" {
		t.Errorf("unexpected autonyms: ja=%q zh-Hans=%q zh-Hant=%q en=%q",
			Autonym("ja"), Autonym("zh-Hans"), Autonym("zh-Hant"), Autonym("en"))
	}
}

func TestTextLazyAndPseudo(t *testing.T) {
	if err := syslocale.SetLanguages("en", "ja", "zh-Hans"); err != nil {
		t.Fatal(err)
	}
	if err := host.LocaleSetDevOverride(""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = host.LocaleSetDevOverride("")
		_ = syslocale.SetLanguages("en")
	})

	msg := Dynamic(func(loc string) string {
		switch loc {
		case "ja":
			return "設定"
		case "zh-Hans":
			return "设置"
		default:
			if IsPseudo(loc) {
				return Pseudo(loc, "Settings")
			}
			return "Settings"
		}
	})
	if msg.In("ja") != "設定" || msg.In("zh-Hans") != "设置" || msg.In("en") != "Settings" {
		t.Fatalf("unexpected msg.In results")
	}
	if !strings.HasPrefix(msg.In("en-XA"), "[") || !strings.Contains(msg.In("ar-XB"), "\u202eSettings\u202c") {
		t.Fatalf("unexpected pseudo Text outputs: xa=%q xb=%q", msg.In("en-XA"), msg.In("ar-XB"))
	}

	_ = host.LocaleSetDevOverride("ja")
	if got := msg.String(); got != "設定" {
		t.Fatalf("msg.String() = %q, want 設定", got)
	}
	_ = host.LocaleSetDevOverride("en-XA")
	if got := T("Hello"); !strings.HasPrefix(got, "[") {
		t.Fatalf("T(\"Hello\") under en-XA = %q", got)
	}
}

func TestPluralRules(t *testing.T) {
	t.Parallel()
	if PluralCategoryInt("en", 1) != PluralOne || PluralCategoryInt("en", 0) != PluralOther || PluralCategoryInt("en", 2) != PluralOther {
		t.Error("unexpected en plural categories")
	}
	for _, loc := range []string{"ja", "zh-Hans", "zh-Hant", "ko"} {
		if cats := PluralCategories(loc); !slices.Equal(cats, []Plural{PluralOther}) {
			t.Errorf("%s PluralCategories = %v, want [other]", loc, cats)
		}
		if PluralCategoryInt(loc, 1) != PluralOther {
			t.Errorf("%s PluralCategoryInt(1) != other", loc)
		}
	}
	if PluralCategoryInt("ru", 1) != PluralOne || PluralCategoryInt("ru", 2) != PluralFew || PluralCategoryInt("ru", 5) != PluralMany || PluralCategoryInt("ru", 11) != PluralMany {
		t.Error("unexpected ru plural categories")
	}
	if PluralCategoryInt("ar", 0) != PluralZero || PluralCategoryInt("ar", 2) != PluralTwo || PluralCategoryInt("ar", 5) != PluralFew {
		t.Error("unexpected ar plural categories")
	}
}

func TestFormatNumberDateAndRelativeTime(t *testing.T) {
	t.Parallel()
	if got := FormatInt("en", 1234567); got != "1,234,567" {
		t.Errorf("FormatInt(en) = %q", got)
	}
	if got := FormatInt("de", 1234567); got != "1.234.567" {
		t.Errorf("FormatInt(de) = %q", got)
	}
	if got := FormatNumber("en", 12.5, NumberOptions{MinFractionDigits: 1, MaxFractionDigits: 1}); got != "12.5" {
		t.Errorf("FormatNumber(12.5) = %q", got)
	}
	if got := FormatNumber("de", 12.5, NumberOptions{MinFractionDigits: 2, MaxFractionDigits: 2}); got != "12,50" {
		t.Errorf("FormatNumber(de, 12.5) = %q", got)
	}

	tm := time.Date(2026, time.January, 5, 15, 4, 0, 0, time.UTC)
	if got := FormatDate("en", tm, DateOptions{Skeleton: "Hm"}); got != "15:04" {
		t.Errorf("Hm = %q", got)
	}
	if got := FormatDate("ja", tm, DateOptions{Skeleton: "yMMMEdHm"}); got != "2026年1月5日(月) 15:04" {
		t.Errorf("ja yMMMEdHm = %q", got)
	}
	if got := FormatDate("zh-Hans", tm, DateOptions{Skeleton: "yMMMEdHm"}); got != "2026年1月5日周一 15:04" {
		t.Errorf("zh-Hans yMMMEdHm = %q", got)
	}
	if got := FormatDate("zh-Hant", tm, DateOptions{Skeleton: "yMMMEdHm"}); got != "2026年1月5日 週一 15:04" {
		t.Errorf("zh-Hant yMMMEdHm = %q", got)
	}
	if got := FormatDate("en", tm, DateOptions{Skeleton: "yMMMEdHm"}); got != "Mon, Jan 5, 2026, 15:04" {
		t.Errorf("en yMMMEdHm = %q", got)
	}
	if got := FormatDate("en", tm, DateOptions{Date: StyleMedium, Time: StyleShort}); got != "Jan 5, 2026, 3:04 PM" {
		t.Errorf("en Medium/Short = %q", got)
	}
	if got := FormatDate("en", tm, DateOptions{Time: StyleShort, HourCycle: 24}); got != "15:04" {
		t.Errorf("en 24h override = %q, want 15:04", got)
	}
	if got := FormatDate("de", tm, DateOptions{Time: StyleShort, HourCycle: 12}); got != "3:04 PM" {
		t.Errorf("de 12h override = %q, want 3:04 PM", got)
	}

	if got := FormatRelativeTime("en", -1, RelativeDay, RelativeTimeOptions{Auto: true}); got != "yesterday" {
		t.Errorf("en -1d auto = %q", got)
	}
	if got := FormatRelativeTime("ja", -1, RelativeDay, RelativeTimeOptions{Auto: true}); got != "昨日" {
		t.Errorf("ja -1d auto = %q", got)
	}
	if got := FormatRelativeTime("zh-Hans", -1, RelativeDay, RelativeTimeOptions{Auto: true}); got != "昨天" {
		t.Errorf("zh-Hans -1d auto = %q", got)
	}
	if got := FormatRelativeTime("en", -3, RelativeMinute, RelativeTimeOptions{}); got != "3 minutes ago" {
		t.Errorf("en -3m = %q", got)
	}
	if got := FormatRelativeTime("ja", -3, RelativeMinute, RelativeTimeOptions{}); got != "3分前" {
		t.Errorf("ja -3m = %q", got)
	}
	if got := FormatRelativeTime("zh-Hans", -3, RelativeMinute, RelativeTimeOptions{}); got != "3分钟前" {
		t.Errorf("zh-Hans -3m = %q", got)
	}
	if got := FormatRelativeTime("zh-Hant", 2, RelativeHour, RelativeTimeOptions{}); got != "2小時後" {
		t.Errorf("zh-Hant +2h = %q", got)
	}
}

func TestFormattingEdgeCasesAndAllocs(t *testing.T) {
	tm := time.Date(2026, time.May, 18, 14, 30, 5, 0, time.UTC)

	// Non-canonical tags route cleanly via Normalize slow path.
	if got := FormatDate("zh_TW.UTF-8", tm, DateOptions{Skeleton: "yMMMEdHm"}); got != "2026年5月18日 週一 14:30" {
		t.Errorf("zh_TW.UTF-8 date = %q", got)
	}
	if got := FormatDate("ZH-HANT", tm, DateOptions{Date: StyleFull}); got != "2026年5月18日星期一" {
		t.Errorf("ZH-HANT full = %q", got)
	}
	if got := FormatDate("ja_JP", tm, DateOptions{Skeleton: "MMMd"}); got != "5月18日" {
		t.Errorf("ja_JP MMMd = %q", got)
	}
	if got := FormatDate("zh-Hans-CN-u-ca-gregory", tm, DateOptions{Date: StyleMedium, Time: StyleShort}); got != "2026年5月18日 14:30" {
		t.Errorf("zh-Hans-CN ext Medium/Short = %q", got)
	}
	if got := FormatDate("de", tm, DateOptions{Skeleton: "yMMMEdHm"}); got != "Mo, 18. Mai 2026, 14:30" {
		t.Errorf("de yMMMEdHm = %q", got)
	}
	if got := FormatDate("fr", tm, DateOptions{Skeleton: "yMMMM"}); got != "mai 2026" {
		t.Errorf("fr yMMMM = %q", got)
	}
	if got := FormatDate("es", tm, DateOptions{Skeleton: "Md"}); got != "18/5" {
		t.Errorf("es Md = %q", got)
	}
	if got := FormatDate("ko", tm, DateOptions{Date: StyleMedium, Time: StyleMedium}); got != "2026. 5. 18., 오후 2:30:05" {
		t.Errorf("ko Medium/Medium = %q", got)
	}

	// Relative time edge cases across locales and styles.
	if got := FormatRelativeTime("zh_TW.UTF-8", -1, RelativeDay, RelativeTimeOptions{Auto: true}); got != "昨天" {
		t.Errorf("zh_TW.UTF-8 -1d = %q", got)
	}
	if got := FormatRelativeTime("de", 1, RelativeYear, RelativeTimeOptions{Auto: true}); got != "nächstes Jahr" {
		t.Errorf("de +1y = %q", got)
	}
	if got := FormatRelativeTime("fr", -2, RelativeDay, RelativeTimeOptions{}); got != "il y a 2 jours" {
		t.Errorf("fr -2d = %q", got)
	}
	if got := FormatRelativeTime("es", 1.5, RelativeHour, RelativeTimeOptions{Auto: true}); got != "dentro de 1,5 horas" {
		t.Errorf("es +1.5h = %q", got)
	}
	if got := FormatRelativeTime("en", -1, RelativeDay, RelativeTimeOptions{Style: RelativeNarrow}); got != "1d ago" {
		t.Errorf("en narrow = %q", got)
	}

	// Numbers & ints including edge bounds.
	if got := FormatInt("en", 0); got != "0" {
		t.Errorf("FormatInt(0) = %q", got)
	}
	if got := FormatInt("en", 42); got != "42" {
		t.Errorf("FormatInt(42) = %q", got)
	}
	if got := FormatInt("en", -5); got != "-5" {
		t.Errorf("FormatInt(-5) = %q", got)
	}
	if got := FormatInt("en", math.MinInt64); got != "-9,223,372,036,854,775,808" {
		t.Errorf("FormatInt(MinInt64) = %q", got)
	}
	if got := FormatNumber("en", math.Copysign(0, -1), NumberOptions{}); got != "0" {
		t.Errorf("FormatNumber(-0.0) = %q", got)
	}
	if got := FormatNumber("fr", 123456.5, NumberOptions{}); got != "123\u202f456,5" {
		t.Errorf("FormatNumber(fr) = %q", got)
	}
	if got := FormatNumber("en", 12.7, NumberOptions{MaxFractionDigits: 0, HasMaxFractionDigits: true}); got != "13" {
		t.Errorf("FormatNumber(HasMaxFractionDigits=true, 0) = %q, want 13", got)
	}
	if got := FormatNumber("en", 1600, NumberOptions{MaxFractionDigits: 0, HasMaxFractionDigits: true, Compact: true}); got != "2K" {
		t.Errorf("FormatNumber(compact, HasMaxFractionDigits=true, 0) = %q, want 2K", got)
	}
	if got := FormatRelativeTime("en", math.NaN(), RelativeDay, RelativeTimeOptions{}); got != "NaN" {
		t.Errorf("FormatRelativeTime(NaN) = %q, want NaN", got)
	}
	if got := FormatRelativeTime("en", math.Inf(1), RelativeDay, RelativeTimeOptions{}); got != "∞" {
		t.Errorf("FormatRelativeTime(+Inf) = %q, want ∞", got)
	}
	if got := FormatRelativeTime("en", math.Inf(-1), RelativeDay, RelativeTimeOptions{}); got != "-∞" {
		t.Errorf("FormatRelativeTime(-Inf) = %q, want -∞", got)
	}

	// Match with BCP-47 extensions.
	if got := Match([]string{"zh-TW-u-ca-roc"}, []string{"en", "ja", "zh-Hans", "zh-Hant"}); got != "zh-Hant" {
		t.Errorf("Match(zh-TW-u-ca-roc) = %q", got)
	}

	// Zero-alloc guarantees on hot read paths.
	if allocs := testing.AllocsPerRun(100, func() {
		_ = FormatRelativeTime("zh-Hans", -1, RelativeDay, RelativeTimeOptions{Auto: true})
	}); allocs != 0 {
		t.Errorf("FormatRelativeTime(auto) allocs = %.1f, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = FormatDate("zh-Hans", tm, DateOptions{Skeleton: "EEEE"})
	}); allocs != 0 {
		t.Errorf("FormatDate(EEEE) allocs = %.1f, want 0", allocs)
	}
	pref := []string{"zh-TW"}
	sup := []string{"en", "ja", "zh-Hans", "zh-Hant"}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = Match(pref, sup)
	}); allocs != 0 {
		t.Errorf("Match allocs = %.1f, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = FormatInt("en", 42)
	}); allocs != 0 {
		t.Errorf("FormatInt(42) allocs = %.1f, want 0", allocs)
	}
}

func TestSYS25PluralGaCySrHrBsAndPseudo(t *testing.T) {
	t.Parallel()
	// Irish (ga): 1=one, 2=two, 3..6=few, 7..10=many, 11=other.
	if PluralCategoryInt("ga", 1) != PluralOne || PluralCategoryInt("ga", 2) != PluralTwo ||
		PluralCategoryInt("ga", 4) != PluralFew || PluralCategoryInt("ga", 8) != PluralMany ||
		PluralCategoryInt("ga", 11) != PluralOther {
		t.Fatalf("unexpected ga plural categories")
	}
	// Welsh (cy): 0=zero, 1=one, 2=two, 3=few, 6=many, 4/5/7=other.
	if PluralCategoryInt("cy", 0) != PluralZero || PluralCategoryInt("cy", 1) != PluralOne ||
		PluralCategoryInt("cy", 2) != PluralTwo || PluralCategoryInt("cy", 3) != PluralFew ||
		PluralCategoryInt("cy", 6) != PluralMany || PluralCategoryInt("cy", 5) != PluralOther {
		t.Fatalf("unexpected cy plural categories")
	}
	// sr/hr/bs: CLDR cardinal is {one, few, other} (no PluralMany).
	for _, loc := range []string{"sr", "hr", "bs"} {
		if cats := PluralCategories(loc); !slices.Equal(cats, []Plural{PluralOne, PluralFew, PluralOther}) {
			t.Errorf("%s PluralCategories = %v, want [one few other]", loc, cats)
		}
		if PluralCategoryInt(loc, 5) != PluralOther || PluralCategoryInt(loc, 2) != PluralFew || PluralCategoryInt(loc, 1) != PluralOne {
			t.Errorf("%s PluralCategoryInt mismatch", loc)
		}
	}
	// ar-XB pseudo-locale must use English-style {one, other}, not Arabic 6-category rules.
	if PluralCategoryInt("ar-XB", 0) != PluralOther || PluralCategoryInt("ar-XB", 2) != PluralOther || PluralCategoryInt("ar-XB", 1) != PluralOne {
		t.Fatalf("ar-XB used Arabic plural rules instead of pseudo rules")
	}
	if PluralCategory("ar-XB", 0) != PluralOther || PluralCategory("ar-XB", 2) != PluralOther {
		t.Fatalf("PluralCategory(ar-XB) used Arabic rules")
	}
}

func TestSYS26CompactRoundingPromotionZhMOAndNoNegZero(t *testing.T) {
	t.Parallel()
	if got := FormatNumber("en", 999999, NumberOptions{Compact: true}); got != "1M" {
		t.Errorf("FormatNumber(en, 999999, compact) = %q, want 1M", got)
	}
	if got := FormatNumber("en", 999999999, NumberOptions{Compact: true}); got != "1B" {
		t.Errorf("FormatNumber(en, 999999999, compact) = %q, want 1B", got)
	}
	if got := FormatNumber("zh-Hans", 99999999, NumberOptions{Compact: true}); got != "1亿" {
		t.Errorf("FormatNumber(zh-Hans, 99999999, compact) = %q, want 1亿", got)
	}
	if got := FormatNumber("zh-MO", 12345, NumberOptions{Compact: true}); got != "1.2萬" {
		t.Errorf("FormatNumber(zh-MO, 12345, compact) = %q, want 1.2萬", got)
	}
	if got := FormatNumber("zh-MO", 123456789, NumberOptions{Compact: true}); got != "1.2億" {
		t.Errorf("FormatNumber(zh-MO, 123456789, compact) = %q, want 1.2億", got)
	}
	if got := FormatNumber("en", -0.0001, NumberOptions{MaxFractionDigits: 2, HasMaxFractionDigits: true}); got != "0" {
		t.Errorf("FormatNumber(en, -0.0001, maxFrac=2) = %q, want 0", got)
	}
	if got := FormatNumber("en", -0.0001, NumberOptions{MinFractionDigits: 2, MaxFractionDigits: 2, HasMaxFractionDigits: true}); got != "0.00" {
		t.Errorf("FormatNumber(en, -0.0001, frac=2..2) = %q, want 0.00", got)
	}
}

func TestSYS27ResolveIndexScriptEquivalenceAndPseudoGuard(t *testing.T) {
	t.Parallel()
	sup := []string{"en", "zh-CN", "zh-TW", "ar"}
	if got := ResolveIndex("zh-Hans-CN", sup); got != 1 {
		t.Errorf("ResolveIndex(zh-Hans-CN, %v) = %d, want 1", sup, got)
	}
	if got := ResolveIndex("zh-Hant-TW", sup); got != 2 {
		t.Errorf("ResolveIndex(zh-Hant-TW, %v) = %d, want 2", sup, got)
	}
	// Pseudo-locale ar-XB must stay pinned to index 0 (never match "ar").
	if got := ResolveIndex("ar-XB", sup); got != 0 {
		t.Errorf("ResolveIndex(ar-XB, %v) = %d, want 0", sup, got)
	}
}
