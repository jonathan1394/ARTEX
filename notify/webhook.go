package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"text/template"
	"time"
)

// webhookChannel es el adaptador de Webhook genérico: el usuario define URL, método, encabezados y plantilla JSON.
// Gracias a él, esta función no necesita una implementación para cada uno de Slack / Mattermost / Discord /
// sistemas propios: todas esas plataformas se cubren con una plantilla configurable.
type webhookChannel struct{}

func (webhookChannel) Kind() string { return KindWebhook }

// El Webhook genérico no tiene límite oficial; devolver 0 significa no limitar por defecto, y que el usuario decida
// según la capacidad del otro extremo.
func (webhookChannel) DefaultRatePerMin() int { return 0 }

// Se enmascaran url y headers: la propia dirección de destino suele llevar un token y los encabezados personalizados
// suelen contener credenciales de autenticación; ambos aparecerían en lo que devuelve la API, así que hay que
// ocultar los dos.
// El costo es que, para cambiar un solo encabezado al editar, hay que volver a escribir el grupo completo (un valor
// enmascarado se interpreta como «conservar el original»). Es una decisión deliberada: mejor escribirlo una vez
// más que devolver credenciales al navegador.
func (webhookChannel) SecretKeys() []string { return []string{"url", "headers"} }

// El destino es url. Al cambiar url hay que volver a indicar headers; si no, el encabezado Authorization original se
// enviaría tal cual a la dirección nueva, que es justo la vía principal para eludir el enmascarado.
func (webhookChannel) DestinationKeys() []string { return []string{"url"} }

// webhookDefaultTemplate es el cuerpo de respaldo cuando no se definió plantilla: una estructura JSON sencilla que
// cubre la gran mayoría de los receptores propios del tipo «recibir un JSON y guardarlo».
const webhookDefaultTemplate = `{
  "title": {{json .Title}},
  "batch": {{.Batch}},
  "count": {{.Count}},
  "items": [
{{- range $i, $it := .Items}}
{{- if $i}},{{end}}
    {
      "finding_id": {{$it.FindingID}},
      "name": {{json $it.Name}},
      "vulnclass": {{json $it.VulnClass}},
      "severity": {{json $it.Severity}},
      "summary": {{json $it.Summary}},
      "assets": {{json $it.Assets}},
      "detail_url": {{json $it.DetailURL}}
    }
{{- end}}
  ]
}`

// webhookTemplateData es el contexto que se expone a la plantilla del usuario.
type webhookTemplateData struct {
	Title   string
	Batch   bool
	Count   int
	Items   []webhookItem
	HomeURL string
	// SentAt es la hora de este envío (RFC3339), para que el receptor la registre.
	SentAt string
}

type webhookItem struct {
	FindingID     int64
	Name          string
	VulnClass     string
	Severity      string
	SeverityLabel string
	Summary       string
	Assets        []string
	DetailURL     string
	FromStatus    string
	ToStatus      string
	// StatusLabel es la descripción legible del cambio de estado, como «Pendiente → Corregida»; vacío si no es un cambio
	// de estado.
	StatusLabel string
}

func (webhookChannel) Validate(cfg map[string]any) error {
	raw := cfgString(cfg, "url")
	if raw == "" {
		return errors.New("Falta la URL de destino")
	}
	if err := validateHTTPURL(raw); err != nil {
		return fmt.Errorf("URL de destino no válida: %w", err)
	}
	if m := strings.ToUpper(cfgString(cfg, "method")); m != "" && m != http.MethodGet && m != http.MethodPost && m != http.MethodPut && m != http.MethodPatch {
		return fmt.Errorf("Método no admitido %s (opciones: GET/POST/PUT/PATCH)", m)
	}
	if tpl := cfgString(cfg, "body_template"); tpl != "" {
		if _, err := parseWebhookTemplate(tpl); err != nil {
			return fmt.Errorf("error de sintaxis en la plantilla del cuerpo de la solicitud: %w", err)
		}
	}
	return nil
}

func (c webhookChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	method := strings.ToUpper(cfgString(cfg, "method"))
	if method == "" {
		method = http.MethodPost
	}

	// GET no lleva cuerpo: meter el contenido en la query queda fuera de lo que puede hacer la plantilla y tampoco
	// respeta la semántica de GET, así que GET solo sirve para receptores del tipo «basta con llamarlo para disparar».
	var payload any
	if method != http.MethodGet {
		body, err := renderWebhookBody(cfgString(cfg, "body_template"), m)
		if err != nil {
			return 0, Permanent(err)
		}
		// La plantilla produce JSON en forma de cadena; aquí se convierte en json.RawMessage y se envía tal cual, para evitar
		// que un segundo escape meta dentro de una cadena JSON la estructura que el usuario armó con cuidado.
		if !json.Valid([]byte(body)) {
			return 0, Permanent(errors.New("La plantilla del cuerpo de la solicitud no produce JSON válido"))
		}
		payload = json.RawMessage(body)
	}

	headers := cfgMap(cfg, "headers")
	if ct := cfgString(cfg, "content_type"); ct != "" {
		// Se permite sobrescribir, pero se aplica después de headers para que la configuración explícita tenga prioridad.
		if headers == nil {
			headers = map[string]string{}
		}
		headers["Content-Type"] = ct
	}
	if _, err := doJSON(ctx, method, cfgString(cfg, "url"), headers, payload); err != nil {
		return 0, err
	}
	// El Webhook genérico no trunca el cuerpo (el receptor es un servicio del propio usuario y el tamaño lo decide
	// body_template), por eso el lote completo cuenta como entregado.
	return len(m.Items), nil
}

// renderWebhookBody genera el cuerpo de la solicitud con la plantilla del usuario (o la predeterminada).
func renderWebhookBody(tpl string, m Message) (string, error) {
	if strings.TrimSpace(tpl) == "" {
		tpl = webhookDefaultTemplate
	}
	t, err := parseWebhookTemplate(tpl)
	if err != nil {
		return "", fmt.Errorf("error de sintaxis en la plantilla del cuerpo de la solicitud: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, newWebhookTemplateData(m)); err != nil {
		return "", fmt.Errorf("falló la aplicación de la plantilla del cuerpo de la solicitud: %w", err)
	}
	return buf.String(), nil
}

// parseWebhookTemplate interpreta la plantilla.
//
// missingkey=zero hace que las claves de map que faltan se rendericen con su valor cero en lugar de dar error; pero
// el contexto de este archivo es un struct, y su función principal es que range no falle cuando .Items está vacío.
// Lo que de verdad hay que prevenir es que .Items sea nil.
func parseWebhookTemplate(tpl string) (*template.Template, error) {
	return template.New("body").Funcs(webhookTemplateFuncs).Option("missingkey=zero").Parse(tpl)
}

// webhookTemplateFuncs son las funciones auxiliares que se exponen a la plantilla.
var webhookTemplateFuncs = template.FuncMap{
	// json serializa cualquier valor a JSON.
	//
	// Esta función no es un adorno, es imprescindible: sin ella el usuario solo podría interpolar directamente
	// {{.Title}} y, en cuanto el título de una vulnerabilidad tuviera comillas o un salto de línea, todo el cuerpo
	// dejaría de ser JSON válido. El receptor lo rechazaría con un error de «fallo al interpretar el JSON», y nadie
	// imaginaría que la causa son unas comillas en el título.
	"json": func(v any) (string, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	},
	// jsons sirve para incrustar un fragmento JSON dentro de una cadena de otro JSON (aplica un nivel de escape de cadena).
	"jsons": func(v any) (string, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		quoted, err := json.Marshal(string(raw))
		if err != nil {
			return "", err
		}
		// Quita las comillas exteriores: el llamador decide si las pone.
		return string(quoted[1 : len(quoted)-1]), nil
	},
}

func newWebhookTemplateData(m Message) webhookTemplateData {
	d := webhookTemplateData{
		Title:   markdownTitle(m),
		Batch:   m.Batch,
		Count:   len(m.Items),
		HomeURL: m.HomeURL,
		SentAt:  time.Now().Format(time.RFC3339),
		Items:   make([]webhookItem, 0, len(m.Items)),
	}
	for _, it := range m.Items {
		wi := webhookItem{
			FindingID:     it.FindingID,
			Name:          it.Name,
			VulnClass:     it.VulnClass,
			Severity:      it.Severity,
			SeverityLabel: SeverityLabel(it.Severity),
			Summary:       it.Summary,
			Assets:        append([]string{}, it.Assets...),
			DetailURL:     it.DetailURL,
			FromStatus:    it.FromStatus,
			ToStatus:      it.ToStatus,
		}
		if it.IsStatusChange() {
			wi.StatusLabel = StatusLabel(it.FromStatus) + " → " + StatusLabel(it.ToStatus)
		}
		d.Items = append(d.Items, wi)
	}
	return d
}
