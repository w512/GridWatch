// Package stats summarises repeated measurements.
package stats

import (
	"math"
	"slices"
)

// Summary of a set of values. Zero when there were none.
type Summary struct {
	N      int     `json:"n"`
	Median float64 `json:"median"`
	P90    float64 `json:"p90"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
}

// Of summarises values; non-positive entries mean "not measured" and are left out.
func Of(values []float64) Summary {
	v := make([]float64, 0, len(values))
	for _, x := range values {
		if x > 0 && !math.IsInf(x, 0) && !math.IsNaN(x) {
			v = append(v, x)
		}
	}
	if len(v) == 0 {
		return Summary{}
	}
	slices.Sort(v)
	return Summary{N: len(v), Median: Quantile(v, 0.5), P90: Quantile(v, 0.9), Min: v[0], Max: v[len(v)-1]}
}

// Quantile of an ascending slice with linear interpolation.
func Quantile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	pos := q * float64(len(sorted)-1)
	lo := int(pos)
	if lo+1 >= len(sorted) {
		return sorted[len(sorted)-1]
	}
	return sorted[lo] + (pos-float64(lo))*(sorted[lo+1]-sorted[lo])
}
