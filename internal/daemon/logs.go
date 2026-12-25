package daemon

import (
	"strconv"
	"strings"
)

const (
	logRule   = "================================================================================"
	logMarker = logRule + "\n[RUN STARTED]"
)

func extractLastBlock(content string) string {
	if start := strings.LastIndex(content, logMarker); start >= 0 {
		return content[start:]
	}
	return content
}

// Only the header's metadata line identifies a run. A script may print its
// own "Run ID:" lines, and interrupted runs may have no finish marker.
func extractRunBlock(content string, id int64) string {
	want := "Run ID: " + strconv.FormatInt(id, 10)
	_, rest, found := strings.Cut(content, logMarker)
	for found {
		var block string
		block, rest, found = strings.Cut(rest, logMarker)
		_, header, _ := strings.Cut(block, "\n")
		meta, ok := strings.CutPrefix(header, logRule+"\n")
		if !ok {
			continue
		}
		line, _, complete := strings.Cut(meta, "\n")
		field, _, _ := strings.Cut(line, " | ")
		if complete && field == want {
			if found {
				// The next header starts with an extra newline.
				block = strings.TrimSuffix(block, "\n")
			}
			return logMarker + block
		}
	}
	return ""
}

func tailLog(content string, lines int) string {
	if lines == 0 {
		return content
	}
	// Don't count a terminating newline as an extra line.
	content = strings.TrimSuffix(content, "\n")
	start := len(content)
	for range lines {
		start = strings.LastIndexByte(content[:start], '\n')
		if start < 0 {
			return content
		}
	}
	return content[start+1:]
}
