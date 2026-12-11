package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// assetInterceptCandidates extrae las cadenas candidatas de dominio/IP/URL de una entrada de activo por
// insertar, para compararlas con las reglas de intercepción de activos. El host de una URL se separa y
// clasifica, de modo que los activos de servicio/endpoint que «solo traen URL» también puedan coincidir
// con las reglas de dominio/IP.
func assetInterceptCandidates(item assetInputItem) (domains, ips, urls []string) {
	add := func(dst *[]string, s string) {
		if s = strings.TrimSpace(s); s != "" {
			*dst = append(*dst, s)
		}
	}
	add(&domains, item.Domain)
	for _, d := range item.BoundDomains {
		add(&domains, d)
	}
	add(&ips, item.IP)
	add(&ips, item.ServiceIP)
	add(&urls, item.URL)
	if item.URL != "" {
		if u, err := url.Parse(item.URL); err == nil {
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

// assetInputLabel devuelve un identificador breve de un activo por insertar, para el mensaje que explica
// la intercepción.
func assetInputLabel(item assetInputItem) string {
	typ := strings.TrimSpace(item.Type)
	var target string
	switch {
	case strings.TrimSpace(item.Domain) != "":
		target = strings.TrimSpace(item.Domain)
	case strings.TrimSpace(item.URL) != "":
		target = strings.TrimSpace(item.URL)
	case strings.TrimSpace(item.IP) != "":
		target = strings.TrimSpace(item.IP)
	case strings.TrimSpace(item.ServiceIP) != "":
		target = strings.TrimSpace(item.ServiceIP)
	default:
		target = "(desconocido)"
	}
	if typ != "" {
		return fmt.Sprintf("[%s] %s", typ, target)
	}
	return target
}

// =====================================================================
// Herramientas unificadas de inserción de activos
// =====================================================================

// SetAssetStore conecta el store de activos y el de empresas a este ToolSet para que las herramientas
// insert_assets, add_company_scope y list_assets queden activas.
func (t *ToolSet) SetAssetStore(as *db.AssetStore, cs *db.CompanyStore) {
	t.as = as
	t.cs = cs
}

// assetInputItem es un elemento del arreglo "assets" de insert_assets.
type assetInputItem struct {
	Type string `json:"type"` // root_domain|ip|subdomain|app|service|endpoint

	// ---- root_domain / subdomain ----
	Domain      string   `json:"domain"`
	ICP         string   `json:"icp"`
	RecordType  string   `json:"record_type"`
	RecordValue []string `json:"record_value"`

	// ---- ip ----
	IP           string           `json:"ip"`
	BoundDomains []string         `json:"bound_domains"`
	OpenPorts    []db.PortService `json:"open_ports"`

	// ---- app ----
	AppName     string `json:"app_name"`
	BundleID    string `json:"bundle_id"`
	Category    string `json:"category"`
	Description string `json:"description"`
	AppICP      string `json:"app_icp"`
	CompanyID   *int64 `json:"company_id"` // vínculo explícito con la empresa (solo app; los demás se atribuyen solos según el alcance)

	// ---- service (http) ----
	URL           string           `json:"url"`
	Technologies  []string         `json:"technologies"`
	StatusCode    *int             `json:"status_code"`
	ContentLength *int64           `json:"content_length"`
	PageTitle     string           `json:"page_title"`
	FaviconMMH3   string           `json:"favicon_mmh3"`
	Auth          []map[string]any `json:"auth"`
	ServiceName   string           `json:"service_name"`
	ServiceIP     string           `json:"service_ip"` // IP de enriquecimiento opcional

	// ---- service (other) ----
	Port  int    `json:"port"`
	Proto string `json:"proto"`

	// ---- endpoint ----
	Method string           `json:"method"`
	Params []map[string]any `json:"params"`
}

// insertAssets es la herramienta de agente unificada insert_assets.
func (t *ToolSet) insertAssets() actool.CoreTool {
	return writeTool(
		"insert_assets",
		"Registra en lote activos recién descubiertos; se pueden mezclar varios tipos (type: ver la enumeración).\n"+
			"Campos obligatorios por tipo: root_domain→domain; ip→ip (debe ser IPv4/IPv6, no un nombre de host); subdomain→domain; app→app_name; service(HTTP)→url; service(no HTTP)→service_name+port (y al menos uno de ip/domain); endpoint→url+method. El significado de los demás campos está en su descripción.\n"+
			"auth/technologies/params se agregan a lo existente (append), no lo sobrescriben.\n"+
			"Devuelve: {results:[{index,id,type}], errors:[{index,error}]}",
		obj(map[string]any{
			// task_id no se expone al modelo: a qué tarea pertenece el worker lo asigna de forma autoritativa el
			// programa mediante SetTaskID (ver el handler).
			"assets": map[string]any{
				"type":        "array",
				"description": "Arreglo de activos; cada elemento es un registro de activo",
				"items": obj(map[string]any{
					"type": map[string]any{
						"type":        "string",
						"enum":        []string{"root_domain", "ip", "subdomain", "app", "service", "endpoint"},
						"description": "Tipo de activo",
					},
					// root_domain / subdomain
					"domain":      str("Dominio raíz o subdominio (obligatorio para root_domain/subdomain)"),
					"icp":         str("Número de registro ICP (opcional)"),
					"record_type": str("Tipo de registro DNS: A/AAAA/CNAME/MX, etc. (opcional para subdomain)"),
					"record_value": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Lista de valores de resolución DNS (opcional para subdomain, p. ej., [\"1.2.3.4\",\"2.3.4.5\"])",
					},
					// ip
					"ip": str("Dirección IP; debe ser IPv4/IPv6, no un nombre de host (para nombres de host usa el campo domain con type=subdomain); obligatorio para ip; en service/endpoint es opcional y sirve para asociar la IP"),
					"bound_domains": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Lista de dominios asociados a esta IP (opcional para ip)",
					},
					"open_ports": map[string]any{
						"type":        "array",
						"description": "Lista de puertos abiertos (opcional para ip)",
						"items": obj(map[string]any{
							"port":    intp("Número de puerto"),
							"service": str("Nombre del servicio, p. ej., http/ssh/mysql (opcional)"),
						}, "port"),
					},
					// app
					"app_name":    str("Nombre de la aplicación (obligatorio para app)"),
					"bundle_id":   str("Bundle ID (opcional para app)"),
					"category":    str("Categoría de la aplicación (opcional)"),
					"description": str("Descripción de la aplicación (opcional)"),
					"app_icp":     str("Registro ICP de la aplicación (opcional)"),
					"company_id":  intp("id de la empresa propietaria (opcional para app; las aplicaciones no se pueden atribuir automáticamente por scope, hay que indicarlo. El id lo devuelve add_company_scope)"),
					// service (http)
					"url":         str("URL completa, con protocolo y puerto (obligatoria en servicios HTTP; service_type se establece automáticamente en http)"),
					"status_code": intp("Código de estado de la respuesta HTTP, p. ej., 200/301/403/404 (opcional)"),
					"content_length": map[string]any{
						"type":        "integer",
						"description": "Número de bytes del cuerpo de la respuesta HTTP (opcional)",
					},
					"page_title":   str("Contenido de <title> de la página (opcional)"),
					"favicon_mmh3": str("Hash MMH3 del favicon (opcional)"),
					"technologies": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Lista de huellas/tecnologías, p. ej., [\"Nginx\",\"Vue\",\"Bootstrap\"] (opcional)",
					},
					"auth": map[string]any{
						"type":        "array",
						"description": "Lista de credenciales encontradas, cada una con campos como type/username/password (opcional; se agrega, no sobrescribe)",
						"items":       map[string]any{"type": "object"},
					},
					// service (other, no HTTP)
					"service_name": str("Nombre del servicio, p. ej., ssh/mysql/redis (obligatorio en service no HTTP)"),
					"port":         intp("Número de puerto (obligatorio en service no HTTP)"),
					// endpoint
					"method": str("Método HTTP: GET/POST/PUT/PATCH/DELETE, etc. (obligatorio para endpoint)"),
					"params": map[string]any{
						"type":        "array",
						"description": "Lista de parámetros de la solicitud, cada uno con location(query/body/header/path)/name/value/type (opcional; se agrega, no sobrescribe)",
						"items":       map[string]any{"type": "object"},
					},
				}, "type"),
			},
		}, "assets"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("insert_assets no está habilitada: AssetStore no se inicializó"), nil
			}
			var a struct {
				Assets []assetInputItem `json:"assets"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			// task_id lo asigna de forma autoritativa el programa (worker: SetTaskID) y no se acepta del modelo,
			// para evitar que lo omita o lo pase mal y el activo quede sin tarea o en la tarea equivocada. Quienes
			// llaman sin contexto de tarea (auto/pentest/chat) tienen t.taskID=0.
			taskID := t.taskID

			type result struct {
				Index int    `json:"index"`
				ID    int64  `json:"id"`
				Type  string `json:"type"`
			}
			type errEntry struct {
				Index int    `json:"index"`
				Error string `json:"error"`
			}

			var results []result
			var errs []errEntry

			// Las reglas del filtro de activos se cargan una sola vez; si la lectura falla, se omite la evaluación
			// (no se bloquea la inserción).
			// Reglas de intercepción = globales ∪ block a nivel de tarea; reglas de permiso = allow a nivel de
			// tarea.
			blockRules, _ := t.as.ListAssetInterceptRules()
			var allowRules []db.AssetInterceptRule
			if t.taskID > 0 {
				if tb, ta, err := t.as.TaskInterceptRulesSplit(t.taskID); err == nil {
					blockRules = append(blockRules, tb...)
					allowRules = ta
				}
			}

			for i, item := range a.Assets {
				// Filtro de activos: primero intercepción y luego permiso; los activos rechazados no se insertan (se
				// omiten Upsert y los efectos secundarios posteriores).
				domains, ips, urls := assetInterceptCandidates(item)
				if d := db.EvaluateAssetGate(blockRules, allowRules, domains, ips, urls); !d.Allowed {
					errs = append(errs, errEntry{
						Index: i,
						Error: fmt.Sprintf("Activo %s %s; su inserción está prohibida", assetInputLabel(item), d.Reason),
					})
					continue
				}

				typ := strings.TrimSpace(item.Type)
				var id int64
				var err error

				switch typ {
				case "root_domain":
					id, err = t.as.UpsertRootDomain(db.UpsertRootDomainReq{
						Domain: item.Domain,
						ICP:    item.ICP,
						TaskID: taskID,
					})

				case "ip":
					id, err = t.as.UpsertIP(db.UpsertIPReq{
						IP:           item.IP,
						BoundDomains: item.BoundDomains,
						OpenPorts:    item.OpenPorts,
						TaskID:       taskID,
					})

				case "subdomain":
					id, err = t.as.UpsertSubdomain(db.UpsertSubdomainReq{
						Domain:      item.Domain,
						RecordType:  item.RecordType,
						RecordValue: item.RecordValue,
						ICP:         item.ICP,
						TaskID:      taskID,
					})

				case "app":
					id, err = t.as.UpsertApp(db.UpsertAppReq{
						Name:        item.AppName,
						BundleID:    item.BundleID,
						Category:    item.Category,
						Description: item.Description,
						ICP:         item.AppICP,
						CompanyID:   item.CompanyID,
						TaskID:      taskID,
					})

				case "service":
					// distingue HTTP de other por la presencia de url
					if item.URL != "" {
						// el agente puede enviar "ip" o "service_ip" como IP de enriquecimiento; se aceptan ambos
						svcIP := item.ServiceIP
						if svcIP == "" {
							svcIP = item.IP
						}
						id, err = t.as.UpsertHTTPService(db.UpsertHTTPServiceReq{
							URL:           item.URL,
							Technologies:  item.Technologies,
							StatusCode:    item.StatusCode,
							ContentLength: item.ContentLength,
							PageTitle:     item.PageTitle,
							FaviconMMH3:   item.FaviconMMH3,
							Auth:          item.Auth,
							IP:            svcIP,
							TaskID:        taskID,
						})
					} else {
						id, err = t.as.UpsertOtherService(db.UpsertOtherServiceReq{
							Domain:      item.Domain,
							IP:          item.IP,
							Port:        item.Port,
							ServiceName: item.ServiceName,
							Auth:        item.Auth,
							TaskID:      taskID,
						})
					}

				case "endpoint":
					id, err = t.as.UpsertEndpoint(db.UpsertEndpointReq{
						URL:    item.URL,
						Method: item.Method,
						Params: item.Params,
						IP:     item.ServiceIP,
						TaskID: taskID,
					})

				default:
					errs = append(errs, errEntry{Index: i, Error: "unknown type: " + typ})
					continue
				}

				if err != nil {
					errs = append(errs, errEntry{Index: i, Error: err.Error()})
					continue
				}
				results = append(results, result{Index: i, ID: id, Type: typ})
				t.writes.Assets++
				t.anchorOwner(id)
				if taskID > 0 {
					var sourceNodeID *int64
					if t.ownerNode > 0 {
						nodeID := t.ownerNode
						sourceNodeID = &nodeID
					}
					summary := "Registrado por un agente mediante insert_assets"
					if t.ownerNode > 0 {
						summary = fmt.Sprintf("Registrado por la intención #%d del Worker mediante insert_assets", t.ownerNode)
					}
					_ = t.as.SetTaskAssetSource(taskID, id, "agent", summary, sourceNodeID)
				}
				// Incorporación automática al alcance de prueba (source='auto'): solo para este elemento que el worker
				// insertó explícitamente en el nivel superior, se agrega un alcance conservador según su tipo; los
				// activos derivados por side effects no pasan por aquí, así que el alcance no se amplía a ciegas. Con
				// taskID=0 no hace nada.
				// Es independiente del interruptor de cobertura: task_scope es el límite de alcance de la tarea (la base
				// de filtrado de list/consultas); el interruptor de cobertura solo decide si se usa como denominador
				// para calcular la métrica, no si se acumula el alcance en sí.
				{
					svcIP := item.ServiceIP
					if svcIP == "" {
						svcIP = item.IP
					}
					_ = t.as.AddAutoScope(taskID, typ, item.Domain, item.URL, svcIP)
				}
			}

			return jsonResult(map[string]any{
				"results": results,
				"errors":  errs,
			})
		},
	)
}

// addCompanyScope escribe en la tabla company_scope y dispara la atribución de activos.
func (t *ToolSet) addCompanyScope() actool.CoreTool {
	return writeTool(
		"add_company_scope",
		"Agrega dominios/IP/CIDR/registros ICP/palabras clave al [alcance de activos] de una empresa: los dominios, las redes y los ICP reclaman automáticamente los activos que coinciden; las palabras clave solo sirven al agente como orientación sobre el alcance.\n"+
			"El nombre de la empresa es único: si company no existe, se crea; si existe, se reutiliza (solo se incorpora el alcance).\n"+
			"scope lleva un elemento por línea y el sistema lo reconoce automáticamente: dominio raíz / URL / IP individual / segmento CIDR / registro ICP / palabra clave de la empresa.\n"+
			"Es obligatorio explicar en reason en qué se basa la atribución (whois/certificado/ASN, etc.).\n"+
			"Protección: se rechazan los TLD sueltos y los segmentos demasiado amplios (prefijo IPv4 entre /16 y /32, IPv6 entre /32 y /128); las líneas no válidas se omiten y se devuelven en errors.",
		obj(map[string]any{
			"company": str("Nombre de la empresa (se crea si no existe, se reutiliza si existe; el nombre es único)"),
			"scope":   str("Alcance de activos, un elemento por línea: dominio / URL / IP / CIDR / registro ICP / palabra clave de la empresa"),
			"reason":  str("Base de la atribución (evidencia/fuente); obligatorio"),
			"logo":    str("URL del ícono de la empresa (opcional; solo se aplica al crearla)"),
		}, "company", "scope"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.cs == nil {
				return actool.Errorf("add_company_scope no está habilitada: CompanyStore no se inicializó"), nil
			}
			var a struct {
				Company string `json:"company"`
				Scope   string `json:"scope"`
				Reason  string `json:"reason"`
				Logo    string `json:"logo"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if strings.TrimSpace(a.Company) == "" {
				return actool.Errorf("company no puede estar vacío"), nil
			}
			companyID, _, err := t.cs.UpsertCompany(a.Company, a.Logo)
			if err != nil {
				return actool.Errorf("No se pudo crear u obtener la empresa: " + err.Error()), nil
			}
			lines := splitLines(a.Scope)
			added, skipped, invalid, errMsgs := t.cs.AddScope(companyID, lines, a.Reason)
			out := map[string]any{
				"company_id": companyID,
				"added":      added,
				"skipped":    skipped,
				"invalid":    invalid,
			}
			if len(errMsgs) > 0 {
				out["errors"] = errMsgs
			}
			return jsonResult(out)
		},
	)
}

// addTaskScope permite que el agente de planificación agregue alcance de prueba a LA TAREA ACTUAL: el
// denominador de la cobertura y el límite de autorización de la tarea. Lo que descubren los workers
// entra solo al alcance (host exacto) mediante insertAssets; esta herramienta es para AMPLIAR DE FORMA
// DELIBERADA: incorporar al alcance un dominio raíz completo o una empresa completa, o agregar un
// subdominio / ip específico.
func (t *ToolSet) addTaskScope() actool.CoreTool {
	return writeTool(
		"add_task_scope",
		"Agrega alcance de prueba a [esta tarea]: es el límite autorizado de la tarea y también el denominador de la cobertura de pruebas de activos.\n"+
			"kind admite: company (todos los activos de la empresa) / root_domain (todo el dominio raíz, con todos sus subdominios) / subdomain (un subdominio exacto) / ip / cidr / icp / keyword.\n"+
			"Nota: el sistema agrega [automáticamente] al alcance cada host que toca un worker (subdominio exacto); esta herramienta sirve para [ampliarlo de forma deliberada]: incluir todo un dominio raíz o una empresa, o agregar un subdominio/IP concreto.\n"+
			"value: en company, el nombre o id de la empresa (debe existir); en root_domain/subdomain, el dominio; en ip/cidr, la IP o el segmento; en icp/keyword, el número de registro o la palabra clave de la empresa.\n"+
			"Es obligatorio explicar en reason en qué te basas (para auditoría). Para varios elementos usa el arreglo entries.",
		obj(map[string]any{
			"entries": map[string]any{"type": "array", "description": "Por lotes: [{kind, value}]. kind∈company/root_domain/subdomain/ip/cidr/icp/keyword.", "items": map[string]any{"type": "object"}},
			"kind":    str("[Uno solo] company / root_domain / subdomain / ip / cidr / icp / keyword"),
			"value":   str("[Uno solo] nombre o id de la empresa / dominio / IP / CIDR / ICP / palabra clave"),
			"reason":  str("Motivo para agregarlo (para auditoría); obligatorio"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("add_task_scope no está habilitada: AssetStore no se inicializó"), nil
			}
			if t.taskID <= 0 {
				return actool.Errorf("add_task_scope necesita el contexto de una tarea (ahora no hay task)"), nil
			}
			type scopeEntry struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}
			var a struct {
				Entries    []scopeEntry `json:"entries"`
				scopeEntry              // modo de un solo elemento
				Reason     string       `json:"reason"`
			}
			_ = json.Unmarshal(in, &a)
			items := a.Entries
			if len(items) == 0 {
				items = []scopeEntry{a.scopeEntry}
			}
			var added []map[string]any
			errs := map[string]string{}
			for i, e := range items {
				ts, err := t.as.AddAgentScope(t.taskID, strings.TrimSpace(e.Kind), e.Value, a.Reason, "agent")
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				added = append(added, map[string]any{"kind": ts.Kind, "domain": ts.Domain, "net": ts.Net, "value": ts.Value, "company_id": ts.CompanyID})
			}
			out := map[string]any{"added": added}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		},
	)
}

// listUntestedAssets permite que el agente de planificación obtenga a demanda los activos aún sin probar
// del alcance actual + el heredado directamente (filtra por tipo, paginado).
func (t *ToolSet) listUntestedAssets() actool.CoreTool {
	return readTool(
		"list_untested_assets",
		"Consulta los activos dentro del alcance de [esta tarea y las vinculadas directamente] que todavía no cubre ningún anclaje de hechos (el alcance vinculado es de solo lectura; sirve para que tú decidas si hace falta probarlos, no decide por ti).\n"+
			"Se puede filtrar por tipo de activo: root_domain/subdomain/service/app/endpoint/ip.\n"+
			"Paginación: page empieza en 1 y page_size es 10 por defecto. Devuelve {assets:[{id,type,label}], total, page, page_size}. Solo disponible en el contexto de una tarea.",
		obj(map[string]any{
			"type":      str("Filtro por tipo de activo (opcional): root_domain/subdomain/service/app/endpoint/ip"),
			"page":      intp("Número de página, desde 1 (1 por defecto)"),
			"page_size": intp("Cantidad por página (10 por defecto)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("list_untested_assets no está habilitada: AssetStore no se inicializó"), nil
			}
			if t.taskID <= 0 || t.ts == nil {
				return actool.Errorf("list_untested_assets necesita el contexto de una tarea"), nil
			}
			var a struct {
				Type     string `json:"type"`
				Page     int    `json:"page"`
				PageSize int    `json:"page_size"`
			}
			_ = json.Unmarshal(in, &a)
			if a.Page <= 0 {
				a.Page = 1
			}
			if a.PageSize <= 0 {
				a.PageSize = 10
			}
			offset := (a.Page - 1) * a.PageSize
			assets, total, err := t.as.ListUntestedAssetsWithSources(t.taskID, strings.TrimSpace(a.Type), a.PageSize, offset)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"assets": assets, "total": total, "page": a.Page, "page_size": a.PageSize,
			})
		},
	)
}

// listAssets permite que un agente consulte la tabla de activos.
func (t *ToolSet) listAssets() actool.CoreTool {
	return readTool(
		"list_assets",
		"Consulta la biblioteca de activos: búsqueda con expresiones DSL o acceso directo por id/ids; admite paginación. Solo devuelve activos dentro del alcance de prueba de [esta tarea y las vinculadas directamente].\n"+
			"DSL: field=value aproximado (ILIKE) | field==value exacto | field!=value excluir | los campos numéricos admiten > >= < <= | palabra suelta = búsqueda aproximada en todo el texto; combina con AND/OR (AND tiene prioridad) y agrupa con paréntesis. El tipo de activo va en el parámetro type, no en la DSL.\n"+
			"Si no envías id/ids, dsl no puede estar vacío (no se permite consultar todo sin condiciones).\n"+
			"Campos disponibles: domain (dominio raíz/subdominio/de servicio), root_domain, ip, url, page_title, icp, service_name, app_name, method (p. ej., GET/POST), service_type(http|other), record_type (p. ej., A/CNAME), technology (arreglo, = aproximado, == exacto), port/status_code/company_id (enteros).\n"+
			"Ejemplo: status_code>=400 AND technology=shiro ; (port==80 OR port==443) AND technology=nginx",
		obj(map[string]any{
			"dsl":    str(`Expresión de consulta DSL (sintaxis y campos en la descripción de la herramienta). Obligatoria si no envías id/ids.`),
			"type":   str("Filtro por tipo de activo: root_domain|ip|subdomain|app|service|endpoint (campo independiente, combinable con dsl; type solo no basta para consultar, sigue haciendo falta dsl)"),
			"id":     intp("Obtiene directamente un activo por id (opcional, incompatible con dsl/type)"),
			"ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Obtiene directamente varios activos por id (opcional, incompatible con dsl/type)"},
			"limit":  intp("Límite de resultados, 10 por defecto (opcional)"),
			"offset": intp("Desplazamiento de paginación, 0 por defecto (opcional)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("list_assets no está habilitada: AssetStore no se inicializó"), nil
			}
			var a struct {
				DSL    string  `json:"dsl"`
				Type   string  `json:"type"`
				ID     int64   `json:"id"`
				IDs    []int64 `json:"ids"`
				Limit  int     `json:"limit"`
				Offset int     `json:"offset"`
			}
			_ = json.Unmarshal(in, &a)
			if a.Limit <= 0 {
				a.Limit = 10
			}

			var assets []*db.Asset
			var err error
			switch {
			case a.ID > 0:
				assets, err = t.as.GetByIDsInScope(t.taskID, []int64{a.ID})
			case len(a.IDs) > 0:
				assets, err = t.as.GetByIDsInScope(t.taskID, a.IDs)
			case a.DSL != "":
				assets, err = t.as.QueryDSLInScope(a.DSL, a.Type, t.taskID, a.Limit, a.Offset)
			default:
				return actool.Errorf("Si no envías id/ids, dsl no puede estar vacío: no se permite consultar todos los activos sin condiciones; indica un criterio de búsqueda"), nil
			}
			if err != nil {
				return actool.Errorf("Error de DSL: " + err.Error()), nil
			}
			return jsonResult(map[string]any{
				"count":  len(assets),
				"assets": assets,
			})
		},
	)
}

// listCompanies permite que un agente enumere las empresas con su alcance + cantidad de activos.
func (t *ToolSet) listCompanies() actool.CoreTool {
	return readTool(
		"list_companies",
		"Lista las [empresas] de la biblioteca de activos con su alcance (scope) y el número de activos atribuidos. Sirve para ver qué empresas hay y "+
			"obtener company_id (para asociar una app en insert_assets o filtrar por company_id en list_assets). "+
			"search es opcional: filtra por nombre aproximado (sin distinguir mayúsculas); vacío devuelve todas.",
		obj(map[string]any{
			"search": str("Filtra por nombre aproximado de la empresa (opcional, sin distinguir mayúsculas); vacío devuelve todas"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.cs == nil {
				return actool.Errorf("list_companies no está habilitada: CompanyStore no se inicializó"), nil
			}
			var a struct {
				Search string `json:"search"`
			}
			_ = json.Unmarshal(in, &a)
			cos, err := t.cs.ListCompanies()
			if err != nil {
				return actool.Errorf("No se pudieron consultar las empresas: " + err.Error()), nil
			}
			q := strings.ToLower(strings.TrimSpace(a.Search))
			type companyOut struct {
				ID         int64    `json:"id"`
				Name       string   `json:"name"`
				AssetCount int      `json:"asset_count"`
				Scope      []string `json:"scope"`
			}
			out := make([]companyOut, 0, len(cos))
			for _, c := range cos {
				if q != "" && !strings.Contains(strings.ToLower(c.Name), q) {
					continue
				}
				scope := make([]string, 0, len(c.Scope))
				for _, r := range c.Scope {
					scope = append(scope, r.Raw)
				}
				out = append(out, companyOut{ID: c.ID, Name: c.Name, AssetCount: c.AssetCount, Scope: scope})
			}
			return jsonResult(map[string]any{"count": len(out), "companies": out})
		},
	)
}

// splitLines divide una cadena de varias líneas en líneas no vacías y sin espacios en los extremos.
func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// WorkerTools devuelve el conjunto de herramientas para un agente de trabajo.
func (t *ToolSet) WorkerTools() []actool.CoreTool {
	return []actool.CoreTool{
		// list_findings se conserva: antes de reportar una vulnerabilidad, se consultan las ya confirmadas de
		// esta tarea para no reportar la misma dos veces.
		t.listFindings(),
		t.addFinding(), t.recordFact(),
		// gestión de activos (los handlers controlan internamente el store nil).
		// add_company_scope no se da al worker: definir el alcance de activos de la empresa es responsabilidad
		// de la planificación/el agente principal/Auto; el worker solo ejecuta la exploración.
		t.insertAssets(), t.listAssets(),
		// Revisión entre works: el worker también puede reutilizar las observaciones de otros works para no
		// repetir trabajo.
		// search_all_worker_traces: no hace falta conocer antes el intent_id; busca globalmente por palabra
		// clave los pasos que coinciden;
		// get_worker_trace: una vez ubicado un work, lista sus pasos / busca dentro de él / obtiene el contenido
		// completo.
		t.searchAllWorkerTraces(), t.getWorkerTrace(),
		// node_detail: con un intent_id/id de nodo, el worker puede consultar el detalle completo de ese nodo
		// (complementa la revisión de arriba).
		t.nodeDetail(),
		// Las siguientes herramientas siguen SIN darse al worker y quedan solo para planner/main (leer contexto
		// y revisar varios works es responsabilidad de la planificación; el worker solo ejecuta una intención y
		// escribe su resultado): list_facts / list_companies / list_worker_traces.
	}
}

// MainAgentTools devuelve el conjunto de herramientas de la interfaz con humanos.
func (t *ToolSet) MainAgentTools() []actool.CoreTool {
	return []actool.CoreTool{
		t.graphOverview(), t.listFindings(), t.listFacts(), t.nodeDetail(),
		t.expandDigest(), // cold-digest §6.1
		t.getWorkerOutput(), t.getWorkerTrace(), t.searchAllWorkerTraces(), t.addHint(), t.addIntent(),
		// steer_work: una persona puede inyectar en tiempo real una instrucción de corrección a una intención
		// (work) en ejecución (sin interrumpirla ni perder el avance).
		t.steerWorkTool(),
		// set_goals: una persona puede agregar a esta tarea, en plena ejecución, un nuevo objetivo final (el
		// planificador reevalúa con él si se alcanzó).
		t.setGoals(),
		// set_constraints: una persona puede agregar/cambiar, en plena ejecución, las restricciones de operación
		// de esta tarea (allow/deny), que acotan los límites de exploración de planner/worker.
		t.setConstraints(),
		// gestión de activos (los handlers controlan internamente el store nil)
		t.insertAssets(), t.addCompanyScope(), t.listAssets(),
		t.addFinding(), t.recordFact(),
		t.addTaskScope(),
		// list_untested_assets: consulta a demanda los activos sin probar dentro del alcance de esta tarea (tipo
		// + paginación) y decide por sí mismo si completa las pruebas.
		t.listUntestedAssets(),
	}
}

// AllDomainTools devuelve la unión de todas las herramientas de dominio de todos los tipos de agente,
// sin duplicados por nombre (prevalece el orden de mainagent). La usa el servidor para construir un
// registro con el que inyecta herramientas de dominio en agentes (Auto, personalizados) que no tienen un
// ToolSet propio por tarea. Quien llama aporta stores reales; las herramientas se pueden invocar con
// alcance taskID=0.
func (t *ToolSet) AllDomainTools() []actool.CoreTool {
	seen := map[string]bool{}
	var out []actool.CoreTool
	all := append(append(t.MainAgentTools(), t.PlannerTools()...), t.WorkerTools()...)
	for _, tool := range all {
		if !seen[tool.Name()] {
			seen[tool.Name()] = true
			out = append(out, tool)
		}
	}
	return out
}
