package rag

import (
	_ "embed"
	"strings"
	"unicode"
)

//go:embed verification_policy.md
var policyMarkdown string

type chunk struct {
	title string
	body  string
}

func splitPolicy() []chunk {
	raw := strings.TrimSpace(policyMarkdown)
	parts := strings.Split(raw, "\n## ")
	out := make([]chunk, 0, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		title := p
		body := p
		if nl := strings.Index(p, "\n"); nl >= 0 {
			title = strings.TrimSpace(p[:nl])
			body = strings.TrimSpace(p[nl+1:])
		}
		if i == 0 && !strings.HasPrefix(raw, "## ") {
			title = "Overview"
		}
		out = append(out, chunk{title: title, body: body})
	}
	return out
}

func tokenize(s string) map[string]int {
	words := map[string]int{}
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else if b.Len() > 2 {
			w := b.String()
			words[w]++
			b.Reset()
		} else {
			b.Reset()
		}
	}
	if b.Len() > 2 {
		words[b.String()]++
	}
	return words
}

// Retrieve returns the top-k policy sections most relevant to the query text.
func Retrieve(query string, topK int) []string {
	if topK <= 0 {
		topK = 4
	}
	qTokens := tokenize(query)
	chunks := splitPolicy()
	type scored struct {
		score float64
		text  string
	}
	ranked := make([]scored, 0, len(chunks))
	for _, c := range chunks {
		text := "## " + c.title + "\n" + c.body
		tokens := tokenize(text)
		var overlap float64
		for w, n := range qTokens {
			if tokens[w] > 0 {
				overlap += float64(n)
			}
		}
		if overlap > 0 {
			ranked = append(ranked, scored{score: overlap, text: text})
		}
	}
	// Simple selection sort for small N
	for i := 0; i < len(ranked); i++ {
		best := i
		for j := i + 1; j < len(ranked); j++ {
			if ranked[j].score > ranked[best].score {
				best = j
			}
		}
		ranked[i], ranked[best] = ranked[best], ranked[i]
	}
	if len(ranked) == 0 {
		// Fallback: return full policy (truncated in prompt builder if needed)
		return []string{policyMarkdown}
	}
	if len(ranked) > topK {
		ranked = ranked[:topK]
	}
	out := make([]string, len(ranked))
	for i, s := range ranked {
		out[i] = s.text
	}
	return out
}
