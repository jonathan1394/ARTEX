package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// weComMarkdownLimit es el límite estricto del content markdown del bot de grupo de WeCom (bytes, no caracteres).
// Es el límite más ajustado de los seis canales y la razón principal de que exista TruncateBytes.
const weComMarkdownLimit = 4096

// weComChannel implementa el bot de grupo de WeCom.
//
// Características de la plataforma:
//   - Es el único que se autentica mediante la key de la URL y no admite firma, así que la propia dirección del
//     webhook es toda la credencial.
//   - El content markdown admite como máximo 4096 **bytes**; si se supera, se rechaza el mensaje completo (no se
//     trunca). En chino son 3 bytes por carácter, o sea, solo algo más de mil caracteres de cuerpo: hay que
//     truncar en el cliente.
//   - Límite de velocidad de 20 mensajes/minuto, que también se controla limitando en el cliente.
type weComChannel struct{}

func (weComChannel) Kind() string { return KindWeCom }

func (weComChannel) DefaultRatePerMin() int { return 20 }

// En WeCom la única credencial es el Webhook (la key de la URL) y además no admite firma: la dirección completa es
// toda la credencial y no hay otros campos que enmascarar.
func (weComChannel) SecretKeys() []string { return []string{"webhook"} }

// WeCom solo tiene el campo Webhook, que es a la vez destino y credencial, así que no existe el caso de «credenciales
// que quedan tras cambiar la dirección».
func (weComChannel) DestinationKeys() []string { return []string{"webhook"} }

func (weComChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Falta la dirección del Webhook")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("dirección del Webhook no válida: %w", err)
	}
	return nil
}

func (c weComChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	// Un lote de resumen puede ser largo (50 elementos × una línea cada uno + prefijo) y superar 4096 bytes es fácil.
	// Se trunca aquí en lugar de esperar el error de la plataforma: un rechazo significa perder todo el lote, mientras
	// que truncar al menos entrega los primeros elementos.
	content, kept := markdownBody(m, weComMarkdownLimit)
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]any{"content": content},
	}
	raw, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("falló la interpretación de la respuesta de WeCom: %w (%s)", err, snippet(raw))
	}
	if res.ErrCode != 0 {
		// 45009 significa que las llamadas a la API superaron el límite; la ventana de la plataforma es deslizante y
		// reintentar tras la espera progresiva funciona, así que se clasifica de forma explícita como reintentable. Llegar
		// aquí indica que el rate_per_min del cliente es demasiado agresivo: el reintento es solo el respaldo y la
		// solución real es bajar el límite de velocidad de ese canal.
		if res.ErrCode == 45009 {
			return 0, fmt.Errorf("WeCom limitó las solicitudes %d: %s", res.ErrCode, res.ErrMsg)
		}
		// 93000 es key de webhook no válida: fallo permanente, no se arregla solo al reintentar.
		return 0, Permanent(fmt.Errorf("WeCom devolvió el error %d: %s", res.ErrCode, res.ErrMsg))
	}
	return kept, nil
}
