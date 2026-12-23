package i18n

import "math"

// RelativeTimeUnit identifies the unit formatted by FormatRelativeTime.
type RelativeTimeUnit uint8

const (
	RelativeSecond RelativeTimeUnit = iota
	RelativeMinute
	RelativeHour
	RelativeDay
	RelativeWeek
	RelativeMonth
	RelativeYear
)

// RelativeTimeStyle selects verbosity for FormatRelativeTime.
type RelativeTimeStyle uint8

const (
	RelativeLong RelativeTimeStyle = iota
	RelativeShort
	RelativeNarrow
)

// RelativeTimeOptions configures relative time phrasing.
type RelativeTimeOptions struct {
	Auto  bool
	Style RelativeTimeStyle
}

// relativeAutoWords stores natural auto words indexed by [kind][unit][iv+1]
// for integer offsets iv in {-1, 0, +1}.
var relativeAutoWords = [kindCount][7][3]string{
	kindEn: {
		RelativeSecond: {"", "now", ""},
		RelativeDay:    {"yesterday", "today", "tomorrow"},
		RelativeWeek:   {"last week", "this week", "next week"},
		RelativeMonth:  {"last month", "this month", "next month"},
		RelativeYear:   {"last year", "this year", "next year"},
	},
	kindJa: {
		RelativeSecond: {"", "今", ""},
		RelativeDay:    {"昨日", "今日", "明日"},
		RelativeWeek:   {"先週", "今週", "来週"},
		RelativeMonth:  {"先月", "今月", "来月"},
		RelativeYear:   {"昨年", "今年", "来年"},
	},
	kindZhHans: {
		RelativeSecond: {"", "现在", ""},
		RelativeDay:    {"昨天", "今天", "明天"},
		RelativeWeek:   {"上周", "本周", "下周"},
		RelativeMonth:  {"上个月", "本月", "下个月"},
		RelativeYear:   {"去年", "今年", "明年"},
	},
	kindZhHant: {
		RelativeSecond: {"", "現在", ""},
		RelativeDay:    {"昨天", "今天", "明天"},
		RelativeWeek:   {"上週", "本週", "下週"},
		RelativeMonth:  {"上個月", "本月", "下個月"},
		RelativeYear:   {"去年", "今年", "明年"},
	},
	kindKo: {
		RelativeSecond: {"", "지금", ""},
		RelativeDay:    {"어제", "오늘", "내일"},
		RelativeWeek:   {"지난주", "이번 주", "다음 주"},
		RelativeMonth:  {"지난달", "이번 달", "다음 달"},
		RelativeYear:   {"작년", "올해", "내년"},
	},
	kindDe: {
		RelativeSecond: {"", "jetzt", ""},
		RelativeDay:    {"gestern", "heute", "morgen"},
		RelativeWeek:   {"letzte Woche", "diese Woche", "nächste Woche"},
		RelativeMonth:  {"letzten Monat", "diesen Monat", "nächsten Monat"},
		RelativeYear:   {"letztes Jahr", "dieses Jahr", "nächstes Jahr"},
	},
	kindFr: {
		RelativeSecond: {"", "maintenant", ""},
		RelativeDay:    {"hier", "aujourd’hui", "demain"},
		RelativeWeek:   {"la semaine dernière", "cette semaine", "la semaine prochaine"},
		RelativeMonth:  {"le mois dernier", "ce mois-ci", "le mois prochain"},
		RelativeYear:   {"l’année dernière", "cette année", "l’année prochaine"},
	},
	kindEs: {
		RelativeSecond: {"", "ahora", ""},
		RelativeDay:    {"ayer", "hoy", "mañana"},
		RelativeWeek:   {"la semana pasada", "esta semana", "la próxima semana"},
		RelativeMonth:  {"el mes pasado", "este mes", "el próximo mes"},
		RelativeYear:   {"el año pasado", "este año", "el próximo año"},
	},
}

var (
	relJaUnits     = [7]string{"秒", "分", "時間", "日", "週間", "か月", "年"}
	relZhHansUnits = [7]string{"秒钟", "分钟", "小时", "天", "周", "个月", "年"}
	relZhHantUnits = [7]string{"秒", "分鐘", "小時", "天", "週", "個月", "年"}
	relKoUnits     = [7]string{"초", "분", "시간", "일", "주", "개월", "년"}
	relDePastUnits = [7][2]string{
		{"Sekunde", "Sekunden"}, {"Minute", "Minuten"}, {"Stunde", "Stunden"},
		{"Tag", "Tagen"}, {"Woche", "Wochen"}, {"Monat", "Monaten"}, {"Jahr", "Jahren"},
	}
	relDeFutureUnits = [7][2]string{
		{"Sekunde", "Sekunden"}, {"Minute", "Minuten"}, {"Stunde", "Stunden"},
		{"Tag", "Tage"}, {"Woche", "Wochen"}, {"Monat", "Monate"}, {"Jahr", "Jahre"},
	}
	relFrUnits = [7][2]string{
		{"seconde", "secondes"}, {"minute", "minutes"}, {"heure", "heures"},
		{"jour", "jours"}, {"semaine", "semaines"}, {"mois", "mois"}, {"an", "ans"},
	}
	relEsUnits = [7][2]string{
		{"segundo", "segundos"}, {"minuto", "minutos"}, {"hora", "horas"},
		{"día", "días"}, {"semana", "semanas"}, {"mes", "meses"}, {"año", "años"},
	}
	relEnLongUnits = [7][2]string{
		{"second", "seconds"}, {"minute", "minutes"}, {"hour", "hours"},
		{"day", "days"}, {"week", "weeks"}, {"month", "months"}, {"year", "years"},
	}
	relEnShortUnits = [7][2]string{
		{"sec.", "sec."}, {"min.", "min."}, {"hr.", "hr."},
		{"day", "days"}, {"wk.", "wk."}, {"mo.", "mo."}, {"yr.", "yr."},
	}
	relEnNarrowUnits = [7]string{"s", "m", "h", "d", "w", "mo", "y"}
)

// FormatRelativeTime formats value units relative to now (negative = past,
// positive = future). When Auto is true, values -1, 0, +1 return natural words
// such as "yesterday", "today", "last week", "now", etc.
func FormatRelativeTime(locale string, value float64, unit RelativeTimeUnit, opts RelativeTimeOptions) string {
	if math.IsNaN(value) {
		return "NaN"
	}
	if math.IsInf(value, 1) {
		return "∞"
	}
	if math.IsInf(value, -1) {
		return "-∞"
	}
	if unit > RelativeYear {
		return ""
	}
	kind := dateKindFor(locale)
	if opts.Auto && value >= -1.001 && value <= 1.001 {
		if math.Abs(value-math.Round(value)) <= 1e-6 {
			iv := int(math.Round(value))
			if iv >= -1 && iv <= 1 {
				if w := relativeAutoWords[kind][unit][iv+1]; w != "" {
					return w
				}
			}
		}
	}
	past := math.Signbit(value) || value < 0
	abs := math.Abs(value)

	var raw [64]byte
	b := raw[:0]
	switch kind {
	case kindJa:
		b = appendRelativeQty(b, locale, abs)
		b = append(b, relJaUnits[unit]...)
		if past {
			b = append(b, "前"...)
		} else {
			b = append(b, "後"...)
		}
	case kindZhHans:
		b = appendRelativeQty(b, locale, abs)
		b = append(b, relZhHansUnits[unit]...)
		if past {
			b = append(b, "前"...)
		} else {
			b = append(b, "后"...)
		}
	case kindZhHant:
		b = appendRelativeQty(b, locale, abs)
		b = append(b, relZhHantUnits[unit]...)
		if past {
			b = append(b, "前"...)
		} else {
			b = append(b, "後"...)
		}
	case kindKo:
		b = appendRelativeQty(b, locale, abs)
		b = append(b, relKoUnits[unit]...)
		if past {
			b = append(b, " 전"...)
		} else {
			b = append(b, " 후"...)
		}
	case kindDe:
		isOne := PluralCategory(locale, abs) == PluralOne
		u := relDeFutureUnits[unit]
		if past {
			u = relDePastUnits[unit]
		}
		if past {
			b = append(b, "vor "...)
		} else {
			b = append(b, "in "...)
		}
		b = appendRelativeQty(b, locale, abs)
		b = append(b, ' ')
		b = append(b, u[boolIdx(!isOne)]...)
	case kindFr:
		isOne := PluralCategory(locale, abs) == PluralOne
		if past {
			b = append(b, "il y a "...)
		} else {
			b = append(b, "dans "...)
		}
		b = appendRelativeQty(b, locale, abs)
		b = append(b, ' ')
		b = append(b, relFrUnits[unit][boolIdx(!isOne)]...)
	case kindEs:
		isOne := PluralCategory(locale, abs) == PluralOne
		if past {
			b = append(b, "hace "...)
		} else {
			b = append(b, "dentro de "...)
		}
		b = appendRelativeQty(b, locale, abs)
		b = append(b, ' ')
		b = append(b, relEsUnits[unit][boolIdx(!isOne)]...)
	default:
		isOne := PluralCategory(locale, abs) == PluralOne
		switch opts.Style {
		case RelativeNarrow:
			if !past {
				b = append(b, "in "...)
			}
			b = appendRelativeQty(b, locale, abs)
			b = append(b, relEnNarrowUnits[unit]...)
			if past {
				b = append(b, " ago"...)
			}
		case RelativeShort:
			if !past {
				b = append(b, "in "...)
			}
			b = appendRelativeQty(b, locale, abs)
			b = append(b, ' ')
			b = append(b, relEnShortUnits[unit][boolIdx(!isOne)]...)
			if past {
				b = append(b, " ago"...)
			}
		default:
			if !past {
				b = append(b, "in "...)
			}
			b = appendRelativeQty(b, locale, abs)
			b = append(b, ' ')
			b = append(b, relEnLongUnits[unit][boolIdx(!isOne)]...)
			if past {
				b = append(b, " ago"...)
			}
		}
	}
	return string(b)
}

func appendRelativeQty(dst []byte, locale string, abs float64) []byte {
	// float64(math.MaxInt64) rounds up to 2^63 (math.Ldexp(1, 63)); require
	// strictly < math.Ldexp(1, 63) so int64(abs) never overflows to MinInt64.
	if abs == math.Trunc(abs) && abs < math.Ldexp(1, 63) {
		n := int64(abs)
		groupSep := ""
		if n >= 1000 {
			groupSep = symbolsForLocale(locale).group
		}
		return appendGroupedInt(dst, n, groupSep)
	}
	return appendFormattedNumber(dst, locale, abs, NumberOptions{MaxFractionDigits: 2})
}

func boolIdx(b bool) int {
	if b {
		return 1
	}
	return 0
}
