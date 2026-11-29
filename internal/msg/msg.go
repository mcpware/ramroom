// Package msg picks the language of every message ramroom prints or sends
// (spec-ramd-go §6, `language`: "en" by default, "yue" = Cantonese). Each call
// site carries both texts, so they cannot drift apart.
package msg

import "sync/atomic"

var yue atomic.Bool

// SetLang sets the language for this process ("yue" or anything else = English).
func SetLang(l string) { yue.Store(l == "yue") }

// T returns the text in the current language.
func T(cantonese, english string) string {
	if yue.Load() {
		return cantonese
	}
	return english
}
