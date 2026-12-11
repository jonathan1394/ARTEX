package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Repo es el origen de las publicaciones. Está fijo en el código y no es una opción de
// configuración: permitir configurar el origen de actualizaciones equivale a dar un canal de
// ejecución remota de código a cualquiera que pueda cambiar la configuración, y una
// plataforma de pentesting no puede abrir esa puerta.
const Repo = "jonathan1394/ARTEX"

// latestURL es el endpoint de GitHub para la «última versión estable». Omite automáticamente
// los prerelease y los draft.
const latestURL = "https://api.github.com/repos/" + Repo + "/releases/latest"

// allowedHosts limita los dominios a los que puede acceder el proceso de actualización. Junto
// con el checkRedirect de abajo, cualquier salto redirigido a un host fuera de la lista falla
// directamente: es la primera barrera contra el envenenamiento de DNS o un intermediario que
// cambie el binario; la segunda es la comparación con SHA256SUMS.
var allowedHosts = map[string]bool{
	"api.github.com":                       true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true, // almacenamiento de objetos donde residen realmente los archivos del release
	"release-assets.githubusercontent.com": true,
	"raw.githubusercontent.com":            true,
}

// Release contiene los campos de un GitHub Release que nos interesan.
type Release struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []Asset   `json:"assets"`
}

// Asset es un archivo adjunto a un Release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// NewClient construye un cliente HTTP que solo acepta dominios de GitHub. Si proxy está vacío,
// la conexión es directa.
//
// A propósito no reutiliza el Transport por defecto: el proceso de actualización debe pasar
// obligatoriamente por TLS y verificar el certificado, sin que lo afecten ajustes como un
// InsecureSkipVerify definido en otra parte.
func NewClient(proxy string) *http.Client {
	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	if p := strings.TrimSpace(proxy); p != "" {
		if pu, err := url.Parse(p); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   30 * time.Minute, // descarga el paquete completo; un tiempo límite por petición no debe cortarla
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("Demasiadas redirecciones")
			}
			return checkURL(req.URL)
		},
	}
}

// checkURL exige https + lista blanca de dominios.
func checkURL(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("Se rechaza una dirección que no es HTTPS: %s", u.Scheme+"://"+u.Host)
	}
	if !allowedHosts[strings.ToLower(u.Hostname())] {
		return fmt.Errorf("Se rechaza un dominio que no es de GitHub: %s", u.Hostname())
	}
	return nil
}

// FetchLatest consulta la última versión estable.
func FetchLatest(ctx context.Context, c *http.Client) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return nil, err
	}
	if err := checkURL(req.URL); err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "artex-selfupdate")

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("falló el acceso a GitHub (puedes configurar un proxy global en la configuración del sistema): %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusTooManyRequests:
		// La API de GitHub sin autenticación permite 60 peticiones por hora por IP; con una IP de
		// salida compartida es fácil llegar al límite.
		return nil, fmt.Errorf("GitHub limitó las solicitudes (60 por hora); inténtalo más tarde")
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("El repositorio %s todavía no publicó ninguna versión", Repo)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub devolvió %d", resp.StatusCode)
	}

	var rel Release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("falló la interpretación del Release: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, fmt.Errorf("Al Release le falta el tag")
	}
	return &rel, nil
}

// AssetName devuelve el nombre del paquete publicado para la plataforma actual, igual que
// package_binary en build.sh: artex-<versión>-<os>-<arch>.zip (la versión no lleva el
// prefijo v).
func AssetName(tag, goos, goarch string) string {
	return fmt.Sprintf("artex-%s-%s-%s.zip", strings.TrimPrefix(tag, "v"), goos, goarch)
}

// FindAsset busca por nombre un archivo en el Release.
func (r *Release) FindAsset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return Asset{}, false
}
