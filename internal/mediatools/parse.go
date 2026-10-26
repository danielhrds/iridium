package mediatools

import (
	"fmt"
	"strings"
)

func parseVersion(output, name string) (string, string, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	prefix := name + " version "
	if !strings.HasPrefix(lines[0], prefix) {
		return "", "", fmt.Errorf("expected a %s version header; check that the selected file is %s", name, name)
	}
	fields := strings.Fields(strings.TrimPrefix(lines[0], prefix))
	if len(fields) == 0 {
		return "", "", fmt.Errorf("missing %s version", name)
	}
	for _, line := range lines[1:] {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "configuration:"); ok {
			return fields[0], strings.TrimSpace(value), nil
		}
	}
	return "", "", fmt.Errorf("missing %s build configuration", name)
}

func parseCapabilities(output, header string, width int) ([]Capability, error) {
	entries := make([]Capability, 0)
	foundHeader, foundSeparator := false, false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if !foundHeader {
			if trimmed != header {
				return nil, fmt.Errorf("expected %q header", header)
			}
			foundHeader = true
			continue
		}
		if !foundSeparator {
			if strings.Trim(trimmed, "-") == "" {
				foundSeparator = true
				// FFmpeg format tables gained a third flag for device entries.
				if width == 0 {
					width = len(trimmed)
					if width != 2 && width != 3 {
						return nil, fmt.Errorf("unsupported format flag width %d", width)
					}
				}
			}
			continue
		}
		if len(line) <= width+1 || line[0] != ' ' || line[width+1] != ' ' {
			return nil, fmt.Errorf("malformed capability row %q", trimmed)
		}
		flags := line[1 : width+1]
		for _, flag := range flags {
			if flag != '.' && flag != ' ' && (flag < 'A' || flag > 'Z') && flag != 'd' {
				return nil, fmt.Errorf("invalid capability flags %q", flags)
			}
		}
		if width == 6 {
			column, types := 0, "VAS"
			if header == "Codecs:" {
				column, types = 2, "VASDT"
			}
			if !strings.ContainsRune(types, rune(flags[column])) {
				return nil, fmt.Errorf("missing media type in flags %q", flags)
			}
		} else {
			switch flags[:2] {
			case "D ", " E", "DE":
			default:
				return nil, fmt.Errorf("invalid format direction in flags %q", flags)
			}
			if width == 3 && flags[2] != ' ' && flags[2] != 'd' {
				return nil, fmt.Errorf("invalid device flag in %q", flags)
			}
		}
		tail := strings.TrimSpace(line[width+1:])
		name, description, _ := strings.Cut(tail, " ")
		if name == "" || name == "=" || strings.ContainsAny(name, "\t\r") {
			return nil, fmt.Errorf("missing or invalid capability name")
		}
		entries = append(entries, Capability{Name: name, Flags: flags, Description: strings.TrimSpace(description)})
	}
	if !foundHeader || !foundSeparator {
		return nil, fmt.Errorf("missing capability table header or separator")
	}
	return entries, nil
}
