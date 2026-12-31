package audit

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"time"
)

const maxPrivacyBaselineSize = 262144

var privacyChangeSections = []string{
	"commands",
	"desktopVersions",
	"desktopSettings",
	"environment",
	"codex",
	"settings",
	"apps",
}

func parseObservedAt(s string) bool {
	if s == "" {
		return false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return false
}

func toAnyMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[string]string:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out, true
	case map[string]bool:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out, true
	case map[string]int:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out, true
	default:
		return nil, false
	}
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func equalJSONValue(a, b any) bool {
	if fa, oka := asFloat(a); oka {
		if fb, okb := asFloat(b); okb {
			return fa == fb
		}
		return false
	}
	if _, okb := asFloat(b); okb {
		return false
	}
	return reflect.DeepEqual(a, b)
}

// privacyChanges compares a prior snapshot against the current locally validated probe.
// It emits only names from current and never echoes prior values.
func privacyChanges(before, current map[string]any) (map[string]string, error) {
	if before == nil || current == nil {
		return nil, errors.New("invalid privacy baseline")
	}
	if before["schema"] != privacySchema {
		return nil, errors.New("invalid privacy baseline")
	}
	obs, ok := before["observedAt"].(string)
	if !ok || !parseObservedAt(obs) {
		return nil, errors.New("invalid privacy baseline")
	}
	_, beforeHasApps := before["apps"]
	_, currentHasApps := current["apps"]
	if beforeHasApps != currentHasApps {
		return nil, errors.New("invalid privacy baseline")
	}

	changes := make(map[string]string)
	for _, section := range privacyChangeSections {
		rawFields, exists := current[section]
		if !exists || rawFields == nil {
			continue
		}
		fields, ok := toAnyMap(rawFields)
		if !ok {
			return nil, errors.New("invalid privacy baseline")
		}
		var old map[string]any
		rawOld, oldExists := before[section]
		if !oldExists && (section == "desktopVersions" || section == "desktopSettings") {
			old = map[string]any{}
		} else {
			old, ok = toAnyMap(rawOld)
			if !ok {
				return nil, errors.New("invalid privacy baseline")
			}
		}
		for oldKey := range old {
			if _, still := fields[oldKey]; !still {
				changes[section] = "prior fields no longer observed"
				break
			}
		}
		for key, value := range fields {
			label := section + "." + key
			oldVal, had := old[key]
			if !had {
				changes[label] = "new observation"
				continue
			}
			if section != "apps" {
				if !equalJSONValue(value, oldVal) {
					changes[label] = "changed"
				}
				continue
			}
			curApp, okCur := toAnyMap(value)
			priorApp, okPrior := toAnyMap(oldVal)
			if !okCur || !okPrior {
				return nil, errors.New("invalid privacy baseline")
			}
			curProc, okCP := asFloat(curApp["processes"])
			priorProc, okPP := asFloat(priorApp["processes"])
			if !okCP || !okPP {
				return nil, errors.New("invalid privacy baseline")
			}
			running := curProc > 0
			wasRunning := priorProc > 0
			if wasRunning != running {
				if running {
					changes[label] = "now running"
				} else {
					changes[label] = "no longer observed"
				}
			} else if running && !equalJSONValue(priorApp["fileVersion"], curApp["fileVersion"]) {
				if priorApp["fileVersion"] == "unknown" || curApp["fileVersion"] == "unknown" {
					changes[label+".fileVersion"] = "version visibility changed"
				} else {
					changes[label+".fileVersion"] = "version changed"
				}
			}
			if !equalJSONValue(priorApp["nonLoopbackListeners"], curApp["nonLoopbackListeners"]) {
				changes[label+".listeners"] = "count or visibility changed"
			}
		}
	}
	return changes, nil
}

func readPrivacyBaseline(path string) (map[string]any, error) {
	if !strings.HasSuffix(path, ".json") {
		return nil, errors.New("invalid privacy baseline")
	}
	info, ok := isRegularNoFollow(path)
	if !ok || info.Size() > maxPrivacyBaselineSize {
		return nil, errors.New("invalid privacy baseline")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("invalid privacy baseline")
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return nil, errors.New("invalid privacy baseline")
	}
	return data, nil
}
