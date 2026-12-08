package ui

import (
	"strings"
	"unicode"
)

func WrapText(text string, width int) string {
	if width <= 0 || text == "" {
		return text
	}
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		out = append(out, wrapSingleLine(line, width)...)
	}
	return strings.Join(out, "\n")
}

func wrapSingleLine(line string, width int) []string {
	if line == "" || VisibleWidth(line) <= width {
		return []string{line}
	}

	indentLen := 0
	for indentLen < len(line) && (line[indentLen] == ' ' || line[indentLen] == '\t') {
		indentLen++
	}
	indent := line[:indentLen]
	rest := line[indentLen:]
	words := strings.Fields(rest)
	if len(words) == 0 {
		return []string{line}
	}

	indentW := VisibleWidth(indent)
	if indentW >= width-1 {
		indent = ""
		indentW = 0
	}

	var out []string
	cur := indent
	curW := indentW

	appendLongWord := func(word string) {
		chunks := breakWordWithDash(word, max(1, width-indentW))
		for i, chunk := range chunks {
			if i < len(chunks)-1 {
				out = append(out, indent+chunk)
			} else {
				cur = indent + chunk
				curW = indentW + VisibleWidth(chunk)
			}
		}
	}

	for _, word := range words {
		ww := VisibleWidth(word)
		if curW == indentW {
			if curW+ww <= width {
				cur += word
				curW += ww
			} else {
				appendLongWord(word)
			}
			continue
		}
		if curW+1+ww <= width {
			cur += " " + word
			curW += 1 + ww
			continue
		}
		out = append(out, cur)
		cur = indent
		curW = indentW
		if curW+ww <= width {
			cur += word
			curW += ww
		} else {
			appendLongWord(word)
		}
	}
	if cur != "" || len(out) == 0 {
		out = append(out, cur)
	}
	return out
}

func breakWordWithDash(word string, width int) []string {
	if width <= 1 {
		return splitClusters(word)
	}
	clusters := splitClusters(word)
	var chunks []string
	var b strings.Builder
	curW := 0

	for i, cl := range clusters {
		cw := clusterDisplayWidth(cl)
		remaining := 0
		for _, rem := range clusters[i:] {
			remaining += clusterDisplayWidth(rem)
		}
		if curW+remaining <= width {
			for _, rem := range clusters[i:] {
				b.WriteString(rem)
			}
			chunks = append(chunks, b.String())
			return chunks
		}
		if curW > 0 && curW+cw+1 > width {
			b.WriteByte('-')
			chunks = append(chunks, b.String())
			b.Reset()
			curW = 0
		}
		b.WriteString(cl)
		curW += cw
	}
	if b.Len() > 0 {
		chunks = append(chunks, b.String())
	}
	return chunks
}

func splitClusters(s string) []string {
	var clusters []string
	var cur strings.Builder
	for _, r := range s {
		if (unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r)) && cur.Len() > 0 {
			cur.WriteRune(r)
			continue
		}
		if cur.Len() > 0 {
			clusters = append(clusters, cur.String())
			cur.Reset()
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		clusters = append(clusters, cur.String())
	}
	return clusters
}

func clusterDisplayWidth(cluster string) int {
	w := 0
	for _, r := range cluster {
		w += runeDisplayWidth(r)
	}
	return w
}
