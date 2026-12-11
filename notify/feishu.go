package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// feishuChannel implementa el bot personalizado de Feishu (incluido Lark) con tarjetas interactivas.
//
// Características de la plataforma:
//   - El algoritmo de firma es **distinto** al de DingTalk y muy fácil de escribir mal; ver feishuSign.
//   - Igual que DingTalk, mete los errores de negocio en el body de un HTTP 200 (code != 0).
//   - El header de la tarjeta admite plantillas de color; se asigna un color por nivel para que la gravedad se
//     reconozca de un vistazo en la lista de mensajes.
type feishuChannel struct{}

func (feishuChannel) Kind() string { return KindFeishu }

// El bot personalizado de Feishu admite unas 5 solicitudes/segundo; se toma como 100 por minuto.
func (feishuChannel) DefaultRatePerMin() int { return 100 }

// El último tramo de la dirección del Webhook es el identificador único del bot, así que es una credencial.
func (feishuChannel) SecretKeys() []string { return []string{"webhook", "secret"} }

// Por lo mismo: al cambiar la dirección del Webhook hay que volver a indicar el secreto de firma para la nueva.
func (feishuChannel) DestinationKeys() []string { return []string{"webhook"} }

func (feishuChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Falta la dirección del Webhook")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("dirección del Webhook no válida: %w", err)
	}
	return nil
}

func (c feishuChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	card, kept := feishuCard(m)
	payload := map[string]any{
		"msg_type": "interactive",
		"card":     card,
	}
	// Los parámetros de firma van en el mismo nivel que el mensaje y solo aparecen si se configuró secret.
	if secret := cfgString(cfg, "secret"); secret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		payload["timestamp"] = ts
		payload["sign"] = feishuSign(ts, secret)
	}
	raw, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		// Algunas versiones del hook de Feishu usan estos nombres de campo; también se admiten.
		StatusCode    int    `json:"StatusCode"`
		StatusMessage string `json:"StatusMessage"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("falló la interpretación de la respuesta de Feishu: %w (%s)", err, snippet(raw))
	}
	if res.Code != 0 {
		return 0, Permanent(fmt.Errorf("Feishu devolvió el error %d: %s", res.Code, res.Msg))
	}
	if res.StatusCode != 0 {
		return 0, Permanent(fmt.Errorf("Feishu devolvió el error %d: %s", res.StatusCode, res.StatusMessage))
	}
	return kept, nil
}

// feishuSign calcula la firma según las reglas oficiales de Feishu.
//
// Aquí es muy fácil equivocarse: el ejemplo oficial es
//
//	hmac.new(string_to_sign.encode(), digestmod=sha256)
//
// es decir, **key = timestamp + "\n" + secret y message vacío**, y no lo que dicta la intuición,
// «key=secret, message=stringToSign», que es justo el algoritmo de DingTalk. Los dos algoritmos están al revés
// uno del otro: si se copia la implementación del otro, la verificación de firma falla siempre (error 19021).
func feishuSign(timestamp, secret string) string {
	stringToSign := timestamp + "\n" + secret
	mac := hmac.New(sha256.New, []byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// feishuSeverityTemplate asigna a cada nivel de vulnerabilidad una plantilla de color del header de la tarjeta.
// Para niveles desconocidos usa grey y no blue, para no confundirlos con low.
func feishuSeverityTemplate(severity string) string {
	switch severity {
	case "critical":
		return "red"
	case "high":
		return "orange"
	case "medium":
		return "yellow"
	case "low":
		return "blue"
	default:
		return "grey"
	}
}

// feishuMaxCardBytes es un tope conservador del contenido de la tarjeta. Feishu limita su tamaño y rechaza el
// mensaje completo si se supera; se toma un valor claramente menor que el límite oficial para contar también
// el costo del envoltorio JSON.
const feishuMaxCardBytes = 24000

// feishuCard construye la tarjeta interactiva y devuelve la tarjeta y la **cantidad de elementos escritos de verdad**.
// kept sirve para lo mismo que en markdownBody: solo se deben marcar como entregados los elementos que
// realmente entraron en la tarjeta.
func feishuCard(m Message) (map[string]any, int) {
	elements := []any{}
	kept := 0
	if m.Batch {
		// Primero se empaqueta por elementos completos y luego se arma el encabezado: este dice «las N restantes van
		// en el siguiente», y N debe salir de la cantidad que realmente cupo.
		kept = packItemCount(m.Items, feishuMaxCardBytes, markdownReservedBytes, "", byteSize, func(it Item, idx int) string {
			return feishuBatchLine(it, idx+1)
		})
		items := m.Items[:kept]
		elements = append(elements, feishuMarkdownDiv(markdownBatchIntro(m, items, len(m.Items))))
		for i, it := range items {
			elements = append(elements, feishuMarkdownDiv(feishuBatchLine(it, i+1)))
		}
		if m.HomeURL != "" {
			elements = append(elements, feishuButton("Ver todo en la plataforma", m.HomeURL))
		}
	} else if len(m.Items) > 0 {
		kept = 1
		it := m.Items[0]
		elements = append(elements, feishuMarkdownDiv(feishuItemLines(it)))
		if it.DetailURL != "" {
			elements = append(elements, feishuButton("Ver detalle", it.DetailURL))
		}
	}

	card := map[string]any{
		"config":   map[string]any{"wide_screen_mode": true},
		"header":   map[string]any{"title": map[string]any{"tag": "plain_text", "content": markdownTitle(m)}},
		"elements": elements,
	}
	if len(m.Items) > 0 {
		card["header"].(map[string]any)["template"] = feishuSeverityTemplate(m.Items[0].Severity)
	}
	return card, kept
}

func feishuMarkdownDiv(content string) map[string]any {
	return map[string]any{"tag": "div", "text": map[string]any{"tag": "lark_md", "content": content}}
}

func feishuButton(label, url string) map[string]any {
	return map[string]any{
		"tag": "action",
		"actions": []any{map[string]any{
			"tag":  "button",
			"text": map[string]any{"tag": "lark_md", "content": label},
			"url":  url,
			"type": "primary",
		}},
	}
}

// feishuItemLines renderiza el cuerpo lark_md de una vulnerabilidad.
//
// lark_md es un formato de texto de la misma familia que markdown y también interpreta enlaces y énfasis, así
// que todos los campos externos pasan por markdownText (una sola línea + escape); si no, bastaría el título de
// una vulnerabilidad para crear un enlace externo en el que se puede hacer clic dentro de Feishu.
func feishuItemLines(it Item) string {
	out := fmt.Sprintf("**%s · %s**", SeverityLabel(it.Severity), markdownText(it.Title(), 0))
	if it.IsStatusChange() {
		out += fmt.Sprintf("\n**Cambio de estado**: %s → %s",
			markdownText(StatusLabel(it.FromStatus), 0), markdownText(StatusLabel(it.ToStatus), 0))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		out += fmt.Sprintf("\n**Tipo**: %s", markdownText(it.VulnClass, 0))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		out += fmt.Sprintf("\n**Activo**: %s", markdownText(a, 0))
	}
	if it.Summary != "" {
		if s := markdownText(it.Summary, maxSummaryRunes); s != "" {
			out += fmt.Sprintf("\n**Resumen**: %s", s)
		}
	}
	return out
}

// feishuBatchLine renderiza un elemento dentro de la tarjeta de resumen.
func feishuBatchLine(it Item, index int) string {
	line := fmt.Sprintf("**%d. %s · %s**", index, SeverityLabel(it.Severity), markdownText(it.Title(), 0))
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		line += " — " + markdownText(a, 0)
	}
	return line
}
