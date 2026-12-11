package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// telegramTextLimit es el límite (en caracteres) del campo text de sendMessage de Telegram.
const telegramTextLimit = 4096

// telegramChannel implementa la Telegram Bot API.
//
// Características de la plataforma:
//   - La autenticación va completa en el path de la URL (/bot<token>/sendMessage), sin necesidad de firma.
//   - Usa el modo de análisis HTML y no MarkdownV2: MarkdownV2 exige escapar `_*[]()~`>#+-=|{}.!`, 18 caracteres
//     en total, y si falta uno se rechaza el mensaje completo; HTML solo requiere escapar & < >.
//   - Los errores de negocio también se esconden en un HTTP 200; se detectan por el campo ok.
type telegramChannel struct{}

func (telegramChannel) Kind() string { return KindTelegram }

// Telegram admite aproximadamente 1 mensaje/segundo en chats individuales y 20/minuto en grupos. Se toma un valor
// conservador.
func (telegramChannel) DefaultRatePerMin() int { return 20 }

// El Bot Token es una credencial completa; chat_id es solo el destinatario y no es secreto (sin el Token, tenerlo
// no permite enviar mensajes).
func (telegramChannel) SecretKeys() []string { return []string{"bot_token"} }

// base_url decide a qué endpoint de la API se envía el Token (p. ej., un proxy inverso propio); si cambia, hay que
// volver a indicar el Token.
func (telegramChannel) DestinationKeys() []string { return []string{"base_url"} }

func (telegramChannel) Validate(cfg map[string]any) error {
	if cfgString(cfg, "bot_token") == "" {
		return errors.New("Falta el Bot Token")
	}
	if cfgString(cfg, "chat_id") == "" {
		return errors.New("Falta el Chat ID")
	}
	if base := cfgString(cfg, "base_url"); base != "" {
		if err := validateHTTPURL(base); err != nil {
			return fmt.Errorf("dirección de la API no válida: %w", err)
		}
	}
	return nil
}

func (c telegramChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	endpoint, err := telegramEndpoint(cfg)
	if err != nil {
		return 0, Permanent(err)
	}
	text, kept := telegramHTML(m)
	payload := map[string]any{
		"chat_id":                  cfgString(cfg, "chat_id"),
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": false,
	}
	raw, err := doJSON(ctx, "POST", endpoint, nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		OK          bool   `json:"ok"`
		ErrorCode   int    `json:"error_code"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("falló la interpretación de la respuesta de Telegram: %w (%s)", err, snippet(raw))
	}
	if res.OK {
		return kept, nil
	}
	// 429 es límite de velocidad y reintentar tras la espera progresiva funciona; el resto (400 parámetros incorrectos,
	// 401 token incorrecto, 403 bloqueado, 404 el chat no existe) son problemas de configuración y no se arreglan
	// solos al reintentar.
	if res.ErrorCode == 429 {
		return 0, fmt.Errorf("Telegram limitó las solicitudes: %s", res.Description)
	}
	return 0, Permanent(fmt.Errorf("Telegram devolvió el error %d: %s", res.ErrorCode, res.Description))
}

// telegramEndpoint arma la dirección de sendMessage. Con base_url vacío usa la API oficial; con valor, sirve para un
// proxy inverso propio de la Bot API (una necesidad habitual con las redes de China continental).
func telegramEndpoint(cfg map[string]any) (string, error) {
	base := cfgString(cfg, "base_url")
	if base == "" {
		base = "https://api.telegram.org"
	}
	base = strings.TrimSuffix(base, "/")
	token := cfgString(cfg, "bot_token")
	raw := base + "/bot" + token + "/sendMessage"
	u, err := url.Parse(raw)
	if err != nil {
		// No se propaga err: la dirección contiene el Bot Token y, en este punto, ni siquiera se debe devolver addr.
		return "", fmt.Errorf("No se pudo formar la dirección de la API (dirección: %s)", redactRequestTarget(base))
	}
	return u.String(), nil
}

// telegramHTML renderiza el cuerpo HTML y devuelve el cuerpo y la cantidad de elementos escritos de verdad (ver
// Channel.Send).
func telegramHTML(m Message) (string, int) {
	var b strings.Builder
	b.WriteString("<b>" + telegramEscape(markdownTitle(m)) + "</b>\n")
	if m.Batch {
		// El límite de Telegram es en **caracteres**, así que el empaquetado también mide por caracteres (runeSize).
		footer := ""
		if m.HomeURL != "" {
			footer = fmt.Sprintf("\n\n<a href=\"%s\">Ver todo en la plataforma</a>", telegramEscapeAttr(m.HomeURL))
		}
		kept := packItemCount(m.Items, telegramTextLimit, telegramReservedRunes, footer, runeSize, func(it Item, idx int) string {
			return telegramBatchLine(it, idx+1)
		})
		items := m.Items[:kept]
		b.Reset()
		b.WriteString("<b>" + telegramEscape(telegramBatchTitle(m, items, len(m.Items))) + "</b>")
		for i, it := range items {
			b.WriteString("\n" + telegramEscape(telegramBatchLine(it, i+1)))
		}
		b.WriteString(footer)
		return TruncateHTML(b.String(), telegramTextLimit), kept
	}
	if len(m.Items) == 0 {
		return b.String(), 0
	}
	it := m.Items[0]
	if it.IsStatusChange() {
		b.WriteString(fmt.Sprintf("\n<b>Cambio de estado</b>: %s → %s",
			telegramEscape(StatusLabel(it.FromStatus)), telegramEscape(StatusLabel(it.ToStatus))))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		b.WriteString("\n<b>Tipo</b>: " + telegramEscape(it.VulnClass))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		b.WriteString("\n<b>Activo</b>: " + telegramEscape(a))
	}
	if s := OneLine(it.Summary, maxSummaryRunes); s != "" {
		b.WriteString("\n<b>Resumen</b>: " + telegramEscape(s))
	}
	if it.DetailURL != "" {
		b.WriteString(fmt.Sprintf("\n\n<a href=\"%s\">Ver detalle</a>", telegramEscapeAttr(it.DetailURL)))
	}
	return TruncateHTML(b.String(), telegramTextLimit), 1
}

// telegramReservedRunes se reserva para el título del mensaje y el posible aviso de truncado (en caracteres).
const telegramReservedRunes = 160

// telegramBatchLine renderiza un elemento del resumen (sin escapar; el llamador lo escapa todo junto).
func telegramBatchLine(it Item, idx int) string {
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		return fmt.Sprintf("%d. %s · %s — %s", idx, SeverityLabel(it.Severity), it.Title(), a)
	}
	return fmt.Sprintf("%d. %s · %s", idx, SeverityLabel(it.Severity), it.Title())
}

// telegramBatchTitle renderiza la línea de título del mensaje de resumen. Usa la cantidad que **este mensaje contiene
// de verdad** y no el total del lote; si no, el lector creería que el número del encabezado es todo.
func telegramBatchTitle(m Message, items []Item, total int) string {
	title := fmt.Sprintf("Resumen de vulnerabilidades · %d en total", total)
	if extra := total - len(items); extra > 0 {
		title += fmt.Sprintf("(Se muestran las %d primeras; las %d restantes van en el siguiente)", len(items), extra)
	}
	if m.WindowMinutes > 0 {
		title = fmt.Sprintf("Últimos %d minutos · %s", m.WindowMinutes, title)
	}
	return title
}

// telegramEscape escapa contenido de texto HTML.
// Telegram solo reconoce estas tres entidades; las entidades ya presentes, como &amp;, se escapan por segunda vez, y
// ese es justo el comportamiento deseado: queremos mostrar los caracteres originales, no permitir que el
// usuario inyecte HTML.
func telegramEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// telegramEscapeAttr escapa valores de atributos HTML. Además del escape de texto hay que tratar las comillas: si
// la URL las trae, cerrarían el atributo href antes de tiempo y lo que sigue sería un punto de inyección.
func telegramEscapeAttr(s string) string {
	s = telegramEscape(s)
	s = strings.ReplaceAll(s, "\"", "&quot;")
	return s
}
