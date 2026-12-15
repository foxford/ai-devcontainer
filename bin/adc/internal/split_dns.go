package shared

// SplitDNS maps each routing domain to its resolvers. The empty suffix
// preserves Docker's upstream list for names outside the split DNS zones.
type SplitDNS map[string][]string
