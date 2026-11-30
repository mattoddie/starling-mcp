package analysis

import "strings"

var specialLabels = map[string]string{
	"":         "Uncategorised",
	"NONE":     "Uncategorised",
	"OTHER":    "Other",
	"GENERAL":  "General",
	"MULTIPLE": "Multiple categories",
}

var acronyms = map[string]bool{"VAT": true, "DIY": true, "PAYE": true, "NI": true}

// CategoryLabel turns a Starling spending category into words:
// "EATING_OUT" becomes "Eating out", "VAT" stays "VAT".
func CategoryLabel(c string) string {
	if l, ok := specialLabels[c]; ok {
		return l
	}
	words := strings.Split(strings.ToLower(c), "_")
	for i, w := range words {
		if acronyms[strings.ToUpper(w)] {
			words[i] = strings.ToUpper(w)
		}
	}
	s := strings.Join(words, " ")
	if r := []rune(s); !acronyms[strings.ToUpper(words[0])] {
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
		s = string(r)
	}
	return s
}
