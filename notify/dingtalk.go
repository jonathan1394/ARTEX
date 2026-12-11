package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"
)

// dingTalkChannel implementa el bot personalizado de DingTalk.
//
// Características de la plataforma (explican las decisiones de esta implementación):
//   - Límite de 20 mensajes/minuto por bot; el exceso se descarta en silencio (el HTTP aún puede ser 200),
//     así que la limitación debe hacerse en el cliente; ver DefaultRatePerMin.
//   - Seguridad, una de tres opciones: firma / palabra clave personalizada / lista blanca de IP. La firma es
//     la única que no depende del contenido del mensaje, por eso solo se admite la firma (también se admite
//     un webhook a secas, sin ninguna de las tres).
//   - Tanto el éxito como el fallo devuelven HTTP 200 y se distinguen por el errcode del body; si no se
//     revisa errcode, un envío fallido queda registrado como exitoso.
type dingTalkChannel struct{}

func (dingTalkChannel) Kind() string { return KindDingTalk }

func (dingTalkChannel) DefaultRatePerMin() int { return 20 }

// La dirección del Webhook de DingTalk lleva el access_token, así que ella misma es una credencial y se
// enmascara completa.
func (dingTalkChannel) SecretKeys() []string { return []string{"webhook", "secret"} }

// El destino es la propia dirección del Webhook de DingTalk; al cambiarla hay que volver a indicar de forma
// explícita el secreto de firma para la dirección nueva.
func (dingTalkChannel) DestinationKeys() []string { return []string{"webhook"} }

func (dingTalkChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Falta la dirección del Webhook")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("dirección del Webhook no válida: %w", err)
	}
	return nil
}

// Send entrega un mensaje una vez. Si hay enlace de retorno y es un solo elemento usa ActionCard (con botón);
// si no, usa markdown.
func (c dingTalkChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	hook := cfgString(cfg, "webhook")
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	endpoint, err := dingTalkSignedURL(hook, cfgString(cfg, "secret"), time.Now())
	if err != nil {
		return 0, Permanent(err)
	}

	title := markdownTitle(m)
	// El cuerpo markdown de DingTalk no tiene un límite de bytes definido, pero se pone un tope de protección para
	// evitar que el campo de evidencia crezca de forma anormal.
	text, kept := markdownBody(m, 20000)

	var payload any
	if !m.Batch && len(m.Items) == 1 && m.Items[0].DetailURL != "" {
		payload = map[string]any{
			"msgtype": "actionCard",
			"actionCard": map[string]any{
				"title":          title,
				"text":           text,
				"btnOrientation": "0",
				"singleTitle":    "Ver detalle",
				"singleURL":      m.Items[0].DetailURL,
			},
		}
	} else {
		payload = map[string]any{
			"msgtype":  "markdown",
			"markdown": map[string]any{"title": title, "text": text},
		}
	}

	raw, err := doJSON(ctx, "POST", endpoint, nil, payload)
	if err != nil {
		return 0, err
	}
	// DingTalk esconde los errores de negocio en una respuesta 200.
	var res struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("falló la interpretación de la respuesta de DingTalk: %w (%s)", err, snippet(raw))
	}
	if res.ErrCode != 0 {
		// 301000 es fallo de verificación de firma y 310000 es palabra clave que no coincide: ambos son errores de
		// configuración y no se arreglan solos al reintentar.
		return 0, Permanent(fmt.Errorf("DingTalk devolvió el error %d: %s", res.ErrCode, res.ErrMsg))
	}
	return kept, nil
}

// dingTalkSignedURL agrega al webhook los parámetros timestamp y sign según las reglas oficiales de firma.
//
// Regla: cadena a firmar = timestamp + "\n" + secret; la **clave del HMAC-SHA256 también es secret**, y el
// resultado se codifica en base64 y luego para URL. timestamp va en milisegundos. Si secret está vacío, se
// devuelve tal cual, para admitir bots que no tienen activada la firma.
func dingTalkSignedURL(hook, secret string, now time.Time) (string, error) {
	if secret == "" {
		return hook, nil
	}
	ts := strconv.FormatInt(now.UnixMilli(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	u, err := url.Parse(hook)
	if err != nil {
		// No se propaga err: el texto de error de url.Parse lleva la dirección completa (incluido el access_token).
		return "", fmt.Errorf("No se pudo interpretar la dirección del Webhook: %s", redactRequestTarget(hook))
	}
	q := u.Query()
	q.Set("timestamp", ts)
	q.Set("sign", sign)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// validateHTTPURL valida que la dirección sea utilizable y el protocolo esté admitido, y revisa si un destino
// con IP literal es de red interna.
//
// Dos puntos que cuidar:
//
//  1. **El mensaje de error debe ir sin datos sensibles**. Lo que devuelve url.Parse es un *url.Error, cuyo
//     Error() lleva la **dirección original completa**, y en las plataformas de esta función la dirección
//     trae la credencial incrustada (access_token de DingTalk, key de WeCom, bot token de Telegram, hook id
//     de Feishu). Antes aquí se hacía directamente `return err`, así que el error «formato de dirección no
//     válido» se llevaba la credencial hacia fuera: la respuesta 400 de la API de prueba, el last_error que
//     se guarda en cada envío, los registros del servidor y la API del historial de envíos.
//
//  2. **Con una IP literal se decide aquí si es interna**; los dominios se dejan para la fase de conexión
//     (blockInternalDial es el punto donde realmente se aplica y también cubre el DNS rebinding). Se hace
//     aquí una vez para avisar ya al guardar la configuración, en lugar de esperar al primer envío fallido.
//
// Limitar los protocolos es defensivo: file:///gopher:// y similares provocarían comportamientos inesperados
// en http.Client (aunque la revisión del scheme ya los bloquea, no hay razón para abrir esa superficie).
func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("La dirección no se puede interpretar (%s)", redactRequestTarget(raw))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("Solo se admite http/https; se recibió %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("falta el nombre de host")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && isBlockedDialIP(ip) && !allowLocalTargets() {
		return fmt.Errorf("Se rechaza el envío a la dirección local o de enlace local %s (si de verdad necesitas enviar a un servicio local, define %s=1)", ip, AllowLocalTargetsEnv)
	}
	return nil
}
