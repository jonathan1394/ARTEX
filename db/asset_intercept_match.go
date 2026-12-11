package db

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Capa de comparación y aplicación de las reglas de intercepción de activos. asset_intercept.go solo se
// encarga de almacenar las reglas; aquí se comparan el dominio/IP/URL del «activo objetivo» con las
// reglas activadas. Las herramientas de los agentes (add_intent, insert_assets) la llaman antes de
// emitir una intención o insertar un activo, y si hay coincidencia se rechaza.

// AssetInterceptKindLabel devuelve la etiqueta legible de kind, usada en los mensajes explicativos para
// el agente.
func AssetInterceptKindLabel(kind string) string {
	switch kind {
	case "exact_domain":
		return "Dominio (exacto)"
	case "exact_ip":
		return "IP (exacta)"
	case "exact_url":
		return "URL (exacta)"
	case "fuzzy_domain":
		return "Dominio (aproximado)"
	case "fuzzy_ip":
		return "IP (aproximada)"
	case "fuzzy_url":
		return "URL (aproximada)"
	case "cidr":
		return "Segmento CIDR"
	}
	return kind
}

// Reason devuelve un motivo de coincidencia legible, con esta forma: Coincide con la regla de
// intercepción de activos [Dominio (aproximado): .gov.cn] (nota).
func (r AssetInterceptRule) Reason() string {
	s := fmt.Sprintf("Coincide con la regla de intercepción de activos [%s: %s]", AssetInterceptKindLabel(r.Kind), r.Pattern)
	if note := strings.TrimSpace(r.Note); note != "" {
		s += " (" + note + ")"
	}
	return s
}

// matchOne determina si una regla activada coincide con los candidatos de dominio/IP/URL dados y
// devuelve el valor concreto que coincidió.
func matchOne(r AssetInterceptRule, domains, ips, urls []string) (string, bool) {
	p := strings.TrimSpace(r.Pattern)
	if p == "" {
		return "", false
	}
	switch r.Kind {
	case "exact_domain":
		for _, d := range domains {
			if strings.EqualFold(strings.TrimSpace(d), p) {
				return d, true
			}
		}
	case "exact_ip":
		for _, ip := range ips {
			if strings.TrimSpace(ip) == p {
				return ip, true
			}
		}
	case "exact_url":
		for _, u := range urls {
			if strings.TrimSpace(u) == p {
				return u, true
			}
		}
	case "fuzzy_domain":
		lp := strings.ToLower(p)
		for _, d := range domains {
			if d != "" && strings.Contains(strings.ToLower(d), lp) {
				return d, true
			}
		}
	case "fuzzy_ip":
		for _, ip := range ips {
			if ip != "" && strings.Contains(ip, p) {
				return ip, true
			}
		}
	case "fuzzy_url":
		lp := strings.ToLower(p)
		for _, u := range urls {
			if u != "" && strings.Contains(strings.ToLower(u), lp) {
				return u, true
			}
		}
	case "cidr":
		_, ipnet, err := net.ParseCIDR(p)
		if err != nil {
			return "", false
		}
		for _, ip := range ips {
			if pip := net.ParseIP(strings.TrimSpace(ip)); pip != nil && ipnet.Contains(pip) {
				return ip, true
			}
		}
	}
	return "", false
}

// MatchAssetInterceptRules devuelve la primera regla activada que coincide con los candidatos de
// dominio/IP/URL dados, junto con el valor concreto que coincidió.
// La usa insert_assets para comparar con la entrada original (assetInputItem aún sin guardar en la base
// de datos).
func MatchAssetInterceptRules(rules []AssetInterceptRule, domains, ips, urls []string) (AssetInterceptRule, string, bool) {
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if v, ok := matchOne(r, domains, ips, urls); ok {
			return r, v, true
		}
	}
	return AssetInterceptRule{}, "", false
}

// interceptCandidates extrae de un activo ya guardado los candidatos de dominio/IP/URL para la
// comparación de intercepción.
// El host de la URL se separa y se clasifica, para que los activos de tipo servicio que «solo traen
// URL» también puedan coincidir con las reglas de dominio/IP.
func (a *Asset) interceptCandidates() (domains, ips, urls []string) {
	add := func(dst *[]string, s string) {
		if s = strings.TrimSpace(s); s != "" {
			*dst = append(*dst, s)
		}
	}
	add(&domains, a.Domain)
	add(&domains, a.RootDomain)
	for _, d := range a.BoundDomains {
		add(&domains, d)
	}
	add(&ips, a.IP)
	add(&urls, a.URL)
	if a.URL != "" {
		if u, err := url.Parse(a.URL); err == nil {
			if h := u.Hostname(); h != "" {
				if net.ParseIP(h) != nil {
					add(&ips, h)
				} else {
					add(&domains, h)
				}
			}
		}
	}
	return domains, ips, urls
}

// InterceptLabel devuelve un identificador breve del activo, usado en los mensajes explicativos para el
// agente.
func (a *Asset) InterceptLabel() string {
	var target string
	switch {
	case a.Domain != "":
		target = a.Domain
	case a.URL != "":
		target = a.URL
	case a.IP != "":
		target = a.IP
	default:
		target = fmt.Sprintf("#%d", a.ID)
	}
	return fmt.Sprintf("Activo #%d[%s] %s", a.ID, a.Type, target)
}

// hasEnabledRule determina si el conjunto de reglas contiene alguna regla activada.
func hasEnabledRule(rules []AssetInterceptRule) bool {
	for _, r := range rules {
		if r.Enabled {
			return true
		}
	}
	return false
}

// AssetGateDecision es el resultado de la compuerta «primero interceptar, luego permitir» para un grupo
// de candidatos.
type AssetGateDecision struct {
	Allowed bool
	Reason  string // motivo del rechazo (sin el identificador del activo); vacío cuando Allowed=true
}

// EvaluateAssetGate ejecuta la evaluación de la compuerta a nivel de tarea:
//  1. Si coincide alguna de las blockRules activadas → rechazar (motivo de la intercepción).
//  2. Si no, cuando allowRules tiene reglas activadas y ninguna coincide → rechazar (fuera del alcance
//     permitido).
//  3. En los demás casos, permitir.
//
// Si allowRules está vacío o no tiene reglas activadas, la compuerta de permiso no se aplica (es decir,
// no se usa lista blanca y se permite todo), para evitar que «no haber configurado reglas de permiso»
// bloquee todos los activos.
func EvaluateAssetGate(blockRules, allowRules []AssetInterceptRule, domains, ips, urls []string) AssetGateDecision {
	if rule, _, ok := MatchAssetInterceptRules(blockRules, domains, ips, urls); ok {
		return AssetGateDecision{Allowed: false, Reason: rule.Reason()}
	}
	if hasEnabledRule(allowRules) {
		if _, _, ok := MatchAssetInterceptRules(allowRules, domains, ips, urls); !ok {
			return AssetGateDecision{Allowed: false, Reason: " no está dentro del alcance permitido (lista blanca) de la tarea; no se permite probarlo"}
		}
	}
	return AssetGateDecision{Allowed: true}
}

// AssetInterceptHit describe un activo rechazado por la compuerta (coincidió con una intercepción o
// está fuera del alcance permitido).
type AssetInterceptHit struct {
	Asset  *Asset
	Reason string // motivo legible
}

// Describe devuelve una explicación legible: información del activo + motivo.
func (h AssetInterceptHit) Describe() string {
	return fmt.Sprintf("%s → %s", h.Asset.InterceptLabel(), h.Reason)
}

// ListAssetInterceptRules delega en el método homónimo de *DB, para que quienes solo tienen un
// AssetStore (como las herramientas de los agentes) también puedan leer las reglas.
func (s *AssetStore) ListAssetInterceptRules() ([]AssetInterceptRule, error) {
	return s.db.ListAssetInterceptRules()
}

// CheckAssetsIntercept carga los activos por id, aplica a cada uno la compuerta «primero interceptar,
// luego permitir» y devuelve todos los activos rechazados. Reglas de intercepción = globales ∪ block a
// nivel de tarea; reglas de permiso = allow a nivel de tarea (solo de esta tarea).
// Si no hay ids, retorna de inmediato. Usa el GetByIDs global (sin el filtro por alcance de la tarea)
// para garantizar que scope no debilite la intercepción.
func (s *AssetStore) CheckAssetsIntercept(taskID int64, ids []int64) ([]AssetInterceptHit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	blockRules, err := s.db.ListAssetInterceptRules()
	if err != nil {
		return nil, err
	}
	var allowRules []AssetInterceptRule
	if taskID > 0 {
		tb, ta, err := s.TaskInterceptRulesSplit(taskID)
		if err != nil {
			return nil, err
		}
		blockRules = append(blockRules, tb...)
		allowRules = ta
	}
	// Sin reglas de intercepción ni reglas de permiso activadas → no hay nada que evaluar, se permite todo.
	if len(blockRules) == 0 && !hasEnabledRule(allowRules) {
		return nil, nil
	}
	assets, err := s.GetByIDs(ids)
	if err != nil {
		return nil, err
	}
	var hits []AssetInterceptHit
	for _, a := range assets {
		domains, ips, urls := a.interceptCandidates()
		if d := EvaluateAssetGate(blockRules, allowRules, domains, ips, urls); !d.Allowed {
			hits = append(hits, AssetInterceptHit{Asset: a, Reason: d.Reason})
		}
	}
	return hits, nil
}
