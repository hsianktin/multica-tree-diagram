package main

import (
	"regexp"
	"strings"
)

const tuiMathPattern = `\$\$[^$]+\$\$|\$[^\s$](?:[^$]*[^\s$])?\$|\\\(.*?\\\)|\\\[.*?\\\]`

var tuiMathToken = regexp.MustCompile(`\\[a-zA-Z]+|[_^](?:\{[^{}]+\}|[a-zA-Z0-9+-])`)
var tuiMathSymbols = map[string]string{
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε", "varepsilon": "ϵ",
	"zeta": "ζ", "eta": "η", "theta": "θ", "iota": "ι", "kappa": "κ", "lambda": "λ", "mu": "μ",
	"nu": "ν", "xi": "ξ", "pi": "π", "rho": "ρ", "sigma": "σ", "tau": "τ", "upsilon": "υ",
	"phi": "φ", "varphi": "ϕ", "chi": "χ", "psi": "ψ", "omega": "ω",
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ", "Pi": "Π",
	"Sigma": "Σ", "Upsilon": "Υ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω",
	"sum": "∑", "prod": "∏", "int": "∫", "infty": "∞", "partial": "∂", "nabla": "∇",
	"times": "×", "cdot": "⋅", "pm": "±", "approx": "≈", "equiv": "≡", "neq": "≠", "ne": "≠",
	"leq": "≤", "le": "≤", "geq": "≥", "ge": "≥", "in": "∈", "notin": "∉", "subseteq": "⊆",
	"cup": "∪", "cap": "∩", "forall": "∀", "exists": "∃", "to": "→", "rightarrow": "→",
	"leftarrow": "←", "Rightarrow": "⇒", "implies": "⇒", "iff": "⇔", "ldots": "…",
}

func tuiFormula(token string) string {
	n := 2
	if token[0] == '$' && !strings.HasPrefix(token, "$$") {
		n = 1
	}
	body := token[n : len(token)-n]
	result := tuiMath(body)
	// Keep unknown commands and ambiguous dollar amounts in source form.
	if strings.Contains(result, `\`) || (n == 1 && result == body && body[0] >= '0' && body[0] <= '9') {
		return token
	}
	return result
}

func tuiMath(body string) string {
	return tuiMathToken.ReplaceAllStringFunc(body, func(token string) string {
		if token[0] == '\\' {
			if symbol, ok := tuiMathSymbols[token[1:]]; ok {
				return symbol
			}
			return token
		}
		from, to := "0123456789+-=()in", "⁰¹²³⁴⁵⁶⁷⁸⁹⁺⁻⁼⁽⁾ⁱⁿ"
		if token[0] == '_' {
			from, to = "0123456789+-=()aehijklmnoprstuvx", "₀₁₂₃₄₅₆₇₈₉₊₋₌₍₎ₐₑₕᵢⱼₖₗₘₙₒₚᵣₛₜᵤᵥₓ"
		}
		var b strings.Builder
		for _, r := range strings.Trim(token[1:], "{}") {
			i := strings.IndexRune(from, r)
			if i < 0 {
				return token
			}
			b.WriteRune([]rune(to)[i])
		}
		return b.String()
	})
}
