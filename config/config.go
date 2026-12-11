// Package config carga la configuración de ejecución desde un archivo JSON; las
// variables de entorno tienen prioridad. Por ahora contiene la conexión a PostgreSQL.
package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Database es la configuración de conexión a PostgreSQL. Define DSN directamente, o
// define los campos por separado y con ellos se arma un DSN.
type Database struct {
	DSN      string `json:"dsn"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	DBName   string `json:"dbname"`
	SSLMode  string `json:"sslmode"`
}

// Config es la estructura del archivo de configuración en disco.
type Config struct {
	Database Database `json:"database"`
	SkillDir string   `json:"skill_dir"`
}

// BaseDir es el directorio que sirve de ancla para todos los artefactos de ejecución
// (config.json y el almacén data/). Es el directorio donde está el binario en
// ejecución, así que un ejecutable distribuido mantiene sus archivos junto a él en
// cualquier sistema operativo (Windows, Linux, …), sin importar el directorio de
// trabajo desde el que se inicie.
//
// Al iniciar con `go run`, el binario es desechable: queda en un directorio temporal
// de compilación (fallo de caché → enlace nuevo) O directamente dentro de la caché de
// compilación de Go (acierto de caché → se ejecuta desde $GOCACHE/.../...-d).
// Detectamos ambos casos y recurrimos al directorio de trabajo actual para que los
// artefactos de desarrollo (data/, transcripciones) y la configuración se resuelvan
// respecto al directorio del proyecto, no a la ubicación del binario desechable.
func BaseDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	dir := filepath.Dir(exe)
	if isGoRunDir(dir) {
		return "." // binario desechable de `go run` → usar el CWD
	}
	return dir
}

// isGoRunDir indica si dir es donde `go run` dejó su ejecutable: bajo el directorio
// temporal del sistema (fallo de caché), o en cualquier lugar dentro de una caché de
// compilación de Go (…/go-build/…, el caso de acierto de caché, que NO está bajo
// os.TempDir(); por eso la comprobación anterior, que solo miraba el temporal, fallaba
// de forma intermitente). En ambos casos el binario es desechable, así que config/data
// deben resolverse respecto al CWD.
func isGoRunDir(dir string) bool {
	if tmp := os.TempDir(); tmp != "" {
		if rel, err := filepath.Rel(tmp, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
		if seg == "go-build" {
			return true
		}
	}
	return false
}

// Path devuelve la ruta del archivo de configuración. Orden de resolución:
//  1. variable de entorno ARTEX_CONFIG (reemplazo explícito)
//  2. ./config.json en el directorio de trabajo actual (ejecución desde el directorio
//     del proyecto: funciona sin importar dónde puso `go run` el binario temporal o en caché)
//  3. config.json junto al ejecutable (un binario distribuido lo mantiene a su lado)
//
// Gana el primer archivo que exista. Si no existe ninguno, se devuelve la ruta del CWD
// para que el mensaje "not found" señale el directorio del proyecto, que es lo que el
// usuario probablemente esperaba.
func Path() string {
	if v := strings.TrimSpace(os.Getenv("ARTEX_CONFIG")); v != "" {
		return v
	}
	var candidates []string
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "config.json"))
	}
	candidates = append(candidates, filepath.Join(BaseDir(), "config.json"))
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return candidates[0]
}

// Load lee y analiza el archivo de configuración. Si el archivo falta o no se puede
// leer, devuelve un Config vacío (para que quien llama use los valores por defecto) en
// lugar de un error.
func Load() Config {
	var c Config
	b, err := os.ReadFile(Path())
	if err != nil {
		return c
	}
	_ = json.Unmarshal(b, &c)
	return c
}

// SkillDir devuelve el directorio raíz de skills con esta prioridad:
//
//	env ARTEX_SKILL_DIR  >  archivo de configuración (skill_dir)  >  BaseDir()/skills
//
// El directorio se crea si no existe.
func SkillDir() string {
	var d string
	if v := strings.TrimSpace(os.Getenv("ARTEX_SKILL_DIR")); v != "" {
		d = v
	} else if v := strings.TrimSpace(Load().SkillDir); v != "" {
		d = v
	} else {
		d = filepath.Join(BaseDir(), "skills")
	}
	_ = os.MkdirAll(d, 0o755)
	return d
}

// PostgresDSN resuelve la cadena de conexión con esta prioridad:
//
//	env ARTEX_PG_DSN  >  archivo de configuración (database.dsn, o armado con los campos)
//
// NO hay un respaldo integrado: cuando ninguna de las fuentes aporta una configuración
// de base de datos, devuelve un error que nombra la ruta de configuración revisada, para
// que el arranque falle de forma visible en lugar de conectarse en silencio a un valor
// por defecto equivocado. source describe de dónde salió el DSN (para el log de arranque).
func PostgresDSN() (dsn, source string, err error) {
	if v := strings.TrimSpace(os.Getenv("ARTEX_PG_DSN")); v != "" {
		return v, "variable de entorno ARTEX_PG_DSN", nil
	}
	db := Load().Database
	if d := strings.TrimSpace(db.DSN); d != "" {
		return d, "archivo de configuración " + Path() + " (database.dsn)", nil
	}
	if db.Host != "" || db.DBName != "" || db.User != "" {
		return db.buildDSN(), "archivo de configuración " + Path() + " (campo database)", nil
	}
	return "", "", fmt.Errorf("No se encontró la configuración de la base de datos: la variable de entorno ARTEX_PG_DSN no está definida y el archivo de configuración %s no incluye database (dsn o host/user/dbname). Crea ese archivo o define la variable de entorno e inténtalo de nuevo", Path())
}

func (d Database) buildDSN() string {
	host := d.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := d.Port
	if port == 0 {
		port = 5432
	}
	ssl := d.SSLMode
	if ssl == "" {
		ssl = "disable"
	}
	u := url.URL{
		Scheme: "postgres",
		Host:   host + ":" + strconv.Itoa(port),
		Path:   "/" + d.DBName,
	}
	if d.User != "" {
		if d.Password != "" {
			u.User = url.UserPassword(d.User, d.Password)
		} else {
			u.User = url.User(d.User)
		}
	}
	u.RawQuery = url.Values{"sslmode": {ssl}}.Encode()
	return u.String()
}

// String es una vista del DSN resuelto con la contraseña enmascarada, para los logs.
func Redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	if u.User != nil {
		if _, hasPw := u.User.Password(); hasPw {
			u.User = url.UserPassword(u.User.Username(), "****")
		}
	}
	return fmt.Sprintf("%s", u.String())
}
