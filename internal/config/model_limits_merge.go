package config

// MergeModelLimitRows merges per-model limit rows into an endpoint's table -
// the one contract for the loader (#6304) and the web UI handler (#6307):
//
//   - a row replaces the one for that model (the whole row);
//   - rows not mentioned stay, the built-in ones included; {} is a no-op;
//   - an all-zero row clears that model's override - back to the built-in
//     row when builtin publishes one, else removed - the desktop's
//     SetModelLimits convention (it sets context window and max tokens; a
//     row carrying only a timeout or retry override is a row, not a clear),
//     so the table a handler holds in memory equals what the next load
//     merges from the file.
//
// existing and builtin are read only; the result is a fresh table (or
// existing itself for a no-op).
func MergeModelLimitRows(existing, incoming, builtin map[string]ModelLimitConfig) map[string]ModelLimitConfig {
	if len(incoming) == 0 {
		return existing
	}
	merged := make(map[string]ModelLimitConfig, len(existing))
	for model, limit := range existing {
		merged[model] = limit
	}
	for model, limit := range incoming {
		if limit == (ModelLimitConfig{}) {
			if builtIn, ok := builtin[model]; ok {
				merged[model] = builtIn
			} else {
				delete(merged, model)
			}
			continue
		}
		merged[model] = limit
	}
	return merged
}

// BuiltinModelLimits returns the per-model limits table the defaults publish
// for a built-in endpoint (DevEco's catalog), nil for anything else.
func BuiltinModelLimits(vendor, endpoint string) map[string]ModelLimitConfig {
	vc, ok := DefaultConfig().Vendors[vendor]
	if !ok {
		return nil
	}
	ep, ok := vc.Endpoints[endpoint]
	if !ok {
		return nil
	}
	return ep.ModelLimits
}
