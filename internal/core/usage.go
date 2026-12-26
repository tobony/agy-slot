package core

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// ParseUsage parses the tab-separated output of the official `agy usage` command.
// Lines that do not match the documented four-column shape are ignored.
func ParseUsage(out string) ([]UsageRow, error) {
	var rows []UsageRow
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		parts := strings.Split(line, "\t")
		if len(parts) != 4 {
			continue
		}
		pct := strings.TrimSpace(parts[2])
		if !strings.HasSuffix(pct, "%") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(pct, "%"))
		if err != nil || n < 0 || n > 100 {
			// Out-of-range percentages mean the format changed; ignore the
			// row rather than act on it.
			continue
		}
		var reset *time.Time
		rst := strings.TrimSpace(parts[3])
		if rst != "" && rst != "-" {
			if t, err := time.Parse(time.RFC3339, rst); err == nil {
				if t.Year() >= 2000 {
					reset = &t
				}
			}
		}
		rows = append(rows, UsageRow{
			Category:  strings.TrimSpace(parts[0]),
			Label:     strings.TrimSpace(parts[1]),
			Remaining: n,
			Reset:     reset,
		})
	}
	if len(rows) == 0 {
		return nil, errors.New("no usage rows found")
	}
	return rows, nil
}

// LooksLikeAuthError is a heuristic and must only be consulted when the
// output could not be parsed as usage rows; a successful usage table that
// merely mentions "login" is not an authentication failure.
func LooksLikeAuthError(out string) bool {
	l := strings.ToLower(out)
	return strings.Contains(l, "sign in") || strings.Contains(l, "login") || strings.Contains(l, "not logged")
}
