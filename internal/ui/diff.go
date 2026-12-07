package ui

import (
	"fmt"
	"strings"
)

const (
	maxDiffOutputLines = 60
	maxDiffMatrixCells = 250000
	diffContextLines   = 3
)

type diffOp struct {
	kind    byte
	oldLine int
	newLine int
	line    string
}

func FormatUnifiedDiff(oldText, newText string, theme Theme) string {
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)
	ops := computeDiffOps(oldLines, newLines)

	oldNum, newNum := 1, 1
	for i := range ops {
		switch ops[i].kind {
		case ' ':
			ops[i].oldLine = oldNum
			ops[i].newLine = newNum
			oldNum++
			newNum++
		case '-':
			ops[i].oldLine = oldNum
			oldNum++
		case '+':
			ops[i].newLine = newNum
			newNum++
		}
	}

	keep := make([]bool, len(ops))
	hasChange := false
	for i, op := range ops {
		if op.kind == ' ' {
			continue
		}
		hasChange = true
		start := max(0, i-diffContextLines)
		end := min(len(ops)-1, i+diffContextLines)
		for j := start; j <= end; j++ {
			keep[j] = true
		}
	}
	if !hasChange {
		return theme.Dim("(no content changes)")
	}

	var out []string
	skipped := false
	for i, op := range ops {
		if !keep[i] {
			if !skipped && len(out) > 0 {
				out = append(out, theme.Cyan("  ··  @@ ... @@"))
				skipped = true
			}
			continue
		}
		skipped = false
		switch op.kind {
		case '-':
			out = append(out, theme.Red(fmt.Sprintf("%4d - %s", op.oldLine, op.line)))
		case '+':
			out = append(out, theme.Green(fmt.Sprintf("%4d + %s", op.newLine, op.line)))
		default:
			out = append(out, fmt.Sprintf("%s   %s", theme.Dim(fmt.Sprintf("%4d", op.newLine)), op.line))
		}
	}

	if len(out) > maxDiffOutputLines {
		omitted := len(out) - maxDiffOutputLines
		out = append(out[:maxDiffOutputLines], theme.Dim(fmt.Sprintf("... (%d more diff lines)", omitted)))
	}
	return strings.Join(out, "\n")
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	raw := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	out := make([]string, len(raw))
	for i, line := range raw {
		out[i] = SanitizeTerminal(strings.TrimSuffix(line, "\r"))
	}
	return out
}

func computeDiffOps(oldLines, newLines []string) []diffOp {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	ops := make([]diffOp, 0, len(oldLines)+len(newLines))
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{kind: ' ', line: oldLines[i]})
	}

	midOld := oldLines[prefix:oldEnd]
	midNew := newLines[prefix:newEnd]
	if len(midOld)*len(midNew) > maxDiffMatrixCells {
		for _, line := range midOld {
			ops = append(ops, diffOp{kind: '-', line: line})
		}
		for _, line := range midNew {
			ops = append(ops, diffOp{kind: '+', line: line})
		}
	} else {
		ops = append(ops, lcsDiffOps(midOld, midNew)...)
	}

	for i := oldEnd; i < len(oldLines); i++ {
		ops = append(ops, diffOp{kind: ' ', line: oldLines[i]})
	}
	return ops
}

func lcsDiffOps(a, b []string) []diffOp {
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	ops := make([]diffOp, 0, m+n)
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			ops = append(ops, diffOp{kind: ' ', line: a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, diffOp{kind: '-', line: a[i]})
			i++
		} else {
			ops = append(ops, diffOp{kind: '+', line: b[j]})
			j++
		}
	}
	for ; i < m; i++ {
		ops = append(ops, diffOp{kind: '-', line: a[i]})
	}
	for ; j < n; j++ {
		ops = append(ops, diffOp{kind: '+', line: b[j]})
	}
	return ops
}
