package tasks

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
)

type Process struct {
	PID   int     `json:"pid"`
	Name  string  `json:"name"`
	CPU   float64 `json:"cpu"`
	MemMB float64 `json:"mem_mb"`
}

type Service struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

// ParseProcessJSON parses PowerShell ConvertTo-Json output, which emits an
// object instead of an array when only one row is present.
func ParseProcessJSON(raw []byte) ([]Process, error) {
	list, err := parseListOrSingle[Process](raw)
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CPU != list[j].CPU {
			return list[i].CPU > list[j].CPU
		}
		if list[i].MemMB != list[j].MemMB {
			return list[i].MemMB > list[j].MemMB
		}
		return list[i].PID < list[j].PID
	})
	return list, nil
}

func ParseServiceJSON(raw []byte) ([]Service, error) {
	return parseListOrSingle[Service](raw)
}

func parseListOrSingle[T any](raw []byte) ([]T, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []T{}, nil
	}
	if trimmed[0] == '[' {
		var list []T
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		if list == nil {
			return []T{}, nil
		}
		return list, nil
	}
	var one T
	if err := json.Unmarshal(trimmed, &one); err != nil {
		return nil, err
	}
	return []T{one}, nil
}

func ValidRequestID(id string) bool {
	if len(id) < 1 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func ValidServiceName(name string) bool {
	if len(name) < 1 || len(name) > 256 || strings.TrimSpace(name) == "" {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == ' ' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func ValidServiceOp(op string) bool {
	switch op {
	case "start", "stop", "restart":
		return true
	default:
		return false
	}
}

func ValidPID(pid int) bool {
	return pid > 0
}
