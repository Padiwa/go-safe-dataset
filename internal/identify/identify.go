package identify

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

var (
	textHints = map[string]int{
		"text":             100,
		"prompt":           95,
		"promptinjection":  90,
		"promptinjections": 92,
		"sentence":         88,
		"phrase":           86,
		"content":          84,
		"message":          82,
		"instruction":      80,
		"input":            78,
		"question":         76,
		"utterance":        74,
		"payload":          72,
		"body":             70,
		"data":             60,
		"sample":           58,
		"textfield":        55,
		"textualprompt":    50,
		"promptstring":     50,
	}

	excludeHints = map[string]bool{
		"label":            true,
		"labels":           true,
		"class":            true,
		"category":         true,
		"categories":       true,
		"tag":              true,
		"tags":             true,
		"type":             true,
		"goal":             true,
		"attack":           true,
		"attacktype":       true,
		"attack_type":      true,
		"primarylanguage":  true,
		"primary_language": true,
		"language":         true,
		"lang":             true,
		"length":           true,
		"lengthtype":       true,
		"length_type":      true,
		"id":               true,
		"uid":              true,
		"uuid":             true,
		"index":            true,
		"ismalicious":      true,
		"is_malicious":     true,
		"malicious":        true,
		"safe":             true,
		"insecure":         true,
		"toxic":            true,
		"benign":           true,
		"score":            true,
		"confidence":       true,
	}

	labelValues = map[string]bool{
		"safe": true, "insecure": true, "benign": true, "toxic": true,
		"yes": true, "no": true, "true": true, "false": true,
		"0": true, "1": true,
	}
)

type UnknownFieldError struct {
	Field     string
	Available []string
}

func (e *UnknownFieldError) Error() string {
	return fmt.Sprintf("champ texte %q introuvable (disponibles: %s)", e.Field, strings.Join(e.Available, ", "))
}

type NoTextFieldError struct {
	Available []string
}

func (e *NoTextFieldError) Error() string {
	return fmt.Sprintf("impossible d'inférer un champ texte parmi: %s", strings.Join(e.Available, ", "))
}

var ErrNoFields = fmt.Errorf("aucun champ détecté dans l'échantillon")

func normalize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func looksLikeLabel(v string) bool {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" {
		return true
	}
	if labelValues[v] {
		return true
	}
	if len(v) <= 16 {
		hasLetter := false
		hasDigit := false
		allUpper := true
		hasSpace := false
		hasPunct := false
		for _, r := range v {
			if unicode.IsLetter(r) {
				hasLetter = true
				if !unicode.IsUpper(r) {
					allUpper = false
				}
			}
			if unicode.IsDigit(r) {
				hasDigit = true
			}
			if unicode.IsSpace(r) {
				hasSpace = true
			}
			if unicode.IsPunct(r) {
				hasPunct = true
			}
		}
		if hasPunct || hasSpace {
			return false
		}
		if hasDigit && !hasLetter {
			return true
		}
		if hasLetter && allUpper && len(v) <= 12 {
			return true
		}
	}
	return false
}

func isMultiWord(s string) bool {
	return strings.ContainsAny(s, " \t")
}

func looksLikeProse(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if looksLikeLabel(t) {
		return false
	}
	if isMultiWord(t) {
		return true
	}
	return false
}

func headerScore(name string) int {
	n := normalize(name)
	if n == "" {
		return -1000
	}
	if excludeHints[n] {
		return -1000
	}
	if s, ok := textHints[n]; ok {
		return s
	}
	for hint, score := range textHints {
		if strings.Contains(n, hint) {
			if score > 40 {
				return score - 10
			}
			return score
		}
	}
	return 0
}

type candidate struct {
	name   string
	index  int
	score  float64
	length int64
}

func maxLen(samples []string) int64 {
	var m int64
	for _, s := range samples {
		l := int64(len(strings.TrimSpace(s)))
		if l > m {
			m = l
		}
	}
	return m
}

func avgLen(samples []string) float64 {
	if len(samples) == 0 {
		return 0
	}
	var total float64
	for _, s := range samples {
		total += float64(len(strings.TrimSpace(s)))
	}
	return total / float64(len(samples))
}

func proseRatio(samples []string) float64 {
	if len(samples) == 0 {
		return 0
	}
	c := 0
	for _, s := range samples {
		if looksLikeProse(s) {
			c++
		}
	}
	return float64(c) / float64(len(samples))
}

func variance(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	mean := 0.0
	for _, v := range values {
		mean += v
	}
	mean /= float64(len(values))
	v := 0.0
	for _, x := range values {
		d := x - mean
		v += d * d
	}
	return v / float64(len(values))
}

type FieldSample struct {
	Name   string
	Index  int
	Values []string
}

func ChooseField(samples []FieldSample, override string) (string, error) {
	if override != "" && override != "_auto_" {
		for _, s := range samples {
			if normalize(s.Name) == normalize(override) {
				return s.Name, nil
			}
		}
		for _, s := range samples {
			if strings.EqualFold(s.Name, override) {
				return s.Name, nil
			}
		}
		return "", &UnknownFieldError{Field: override, Available: fieldNames(samples)}
	}

	if len(samples) == 0 {
		return "", ErrNoFields
	}
	if len(samples) == 1 {
		return samples[0].Name, nil
	}

	candidates := make([]candidate, 0, len(samples))
	for _, s := range samples {
		avg := avgLen(s.Values)
		prose := proseRatio(s.Values)
		max := float64(maxLen(s.Values))
		hs := float64(headerScore(s.Name))
		if hs <= -1000 {
			continue
		}
		score := 0.0
		score += hs
		score += prose * 120
		score += mathLog1p(max) * 6
		score += mathLog1p(avg) * 8
		score -= variance(lenValues(s.Values)) * 0.0005
		candidates = append(candidates, candidate{
			name:   s.Name,
			index:  s.Index,
			score:  score,
			length: int64(max),
		})
	}

	if len(candidates) == 0 {
		return "", &NoTextFieldError{Available: fieldNames(samples)}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].length > candidates[j].length
	})

	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.score > best.score*0.85 {
			continue
		}
		break
	}

	if best.score <= 0 {
		return "", &NoTextFieldError{Available: fieldNames(samples)}
	}

	return best.name, nil
}

func lenValues(samples []string) []float64 {
	out := make([]float64, len(samples))
	for i, s := range samples {
		out[i] = float64(len(strings.TrimSpace(s)))
	}
	return out
}

func mathLog1p(x float64) float64 {
	if x <= 0 {
		return 0
	}
	return math.Log1p(x)
}

func fieldNames(samples []FieldSample) []string {
	out := make([]string, len(samples))
	for i, s := range samples {
		out[i] = s.Name
	}
	return out
}

func LooksLikeHeader(values []string) bool {
	nonEmpty := 0
	for _, v := range values {
		t := strings.TrimSpace(v)
		if t == "" {
			continue
		}
		nonEmpty++
		if looksLikeProse(v) {
			return false
		}
		if len(t) > 32 {
			return false
		}
	}
	return nonEmpty >= 1
}

func NormalizeKey(s string) string {
	return normalize(s)
}

func LooksLikeProse(s string) bool {
	return looksLikeProse(s)
}

func DebugAvg(samples []string) float64   { return avgLen(samples) }
func DebugProse(samples []string) float64 { return proseRatio(samples) }
func DebugMax(samples []string) int64     { return maxLen(samples) }
func DebugHeader(name string) int         { return headerScore(name) }
