package notify

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Este archivo fija los **límites de capacidad** de la plantilla del webhook genérico.
//
// Es el único lugar de todo el paquete donde «una cadena proporcionada por el usuario se
// evalúa como código», así que hay que dejar claro qué puede y qué no puede hacer, y fijar
// esas propiedades con pruebas; de lo contrario, si en el futuro alguien agrega de paso un
// método al contexto de la plantilla o un readFile a FuncMap, la superficie de capacidades
// se ampliaría en silencio y el diff solo parecería una pequeña función inofensiva.

// TestTemplateContextHasNoMethods es la prueba más importante.
//
// text/template llama a los métodos exportados ({{.Foo}} puede leer un campo o llamar a un
// método). Por eso, basta con que el contexto de la plantilla pueda alcanzar **cualquier**
// tipo con métodos exportados para que esos métodos queden expuestos al autor de la
// plantilla. El contexto de esta función es, a propósito, solo datos (únicamente campos
// exportados, cero métodos).
//
// Si esta prueba falla, alguien agregó un método a webhookTemplateData / webhookItem.
// Antes de decidir si se acepta, piensa bien si la plantilla podría usar ese método para
// leer algo que no se quiere exponer.
func TestTemplateContextHasNoMethods(t *testing.T) {
	for _, v := range []any{webhookTemplateData{}, webhookItem{}} {
		typ := reflect.TypeOf(v)
		if n := typ.NumMethod(); n != 0 {
			var names []string
			for i := 0; i < n; i++ {
				names = append(names, typ.Method(i).Name)
			}
			t.Fatalf("%s expone %d métodos (%s): text/template puede llamarlos, "+
				"lo que equivale a abrir las capacidades de esos métodos al autor de la plantilla", typ.Name(), n, strings.Join(names, ", "))
		}
	}
}

// TestTemplateFuncsAreMinimal fija el conjunto de funciones expuestas a la plantilla.
//
// Cada función adicional en FuncMap es una capacidad más. Hoy solo están json / jsons, que
// serializan un valor como fragmento JSON: no pueden leer archivos, enviar solicitudes ni
// ejecutar comandos.
func TestTemplateFuncsAreMinimal(t *testing.T) {
	var got []string
	for name := range webhookTemplateFuncs {
		got = append(got, name)
	}
	sort.Strings(got)
	want := []string{"json", "jsons"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cambió el conjunto de funciones de la plantilla: se obtuvo %v, se esperaba %v. Antes de agregar una función, confirma que no amplíe la superficie de capacidades"+
			" (no puede leer ni escribir archivos, iniciar solicitudes de red ni ejecutar comandos)", got, want)
	}
}

// TestTemplateCannotReachUnknownData cubre los accesos fuera de límites en la plantilla:
// acceder a algo inexistente debe fallar, no devolver algún contenido; además, el mensaje
// de error no debe revelar datos internos.
func TestTemplateCannotReachUnknownData(t *testing.T) {
	_, err := renderWebhookBody(`{"x": {{.Environment}}, "y": {{.Env}}}`, singleMsg())
	if err == nil {
		t.Fatal("acceder a un campo inexistente debería dar error")
	}
	// El error no puede incluir contenido real del contexto de la plantilla (título/resumen de
	// la vulnerabilidad).
	for _, leak := range []string{"inyección SQL", "Inyección SQL", "parámetro id"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("el error de la plantilla filtró contenido del mensaje %q: %v", leak, err)
		}
	}
}

// TestTemplateRenderFailsPermanently: una plantilla mal escrita es un error de configuración
// y reintentar no la arregla. Si se considerara reintentable, una plantilla defectuosa haría
// que cada entrega gastara en vano tres rondas de espera progresiva.
func TestTemplateRenderFailsPermanently(t *testing.T) {
	cfg := map[string]any{
		"url":           "https://example.com/hook",
		"body_template": `{{.Items.`,
	}
	if err := (webhookChannel{}).Validate(cfg); err == nil {
		t.Fatal("un error de sintaxis en la plantilla debería bloquearse al guardar")
	}
	// Aunque se omita la validación y se entregue directamente, debe considerarse un fallo
	// permanente en lugar de reintentar una y otra vez.
	_, err := (webhookChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("una plantilla defectuosa debería ser un fallo permanente, se obtuvo %v", err)
	}
}

// TestTemplateCanOnlyProduceJSON cubre la restricción «el resultado de renderizar la
// plantilla debe ser JSON válido». De paso bloquea usos como «generar texto plano con la
// plantilla para activar otro protocolo».
func TestTemplateCanOnlyProduceJSON(t *testing.T) {
	// Una plantilla válida pasa.
	ok := map[string]any{"url": "https://example.com/hook", "body_template": `{"t":{{json .Title}}}`}
	if err := (webhookChannel{}).Validate(ok); err != nil {
		t.Fatalf("una plantilla válida debería pasar la validación: %v", err)
	}
	// Si el resultado no es JSON, debe rechazarse (en lugar de enviarse tal cual).
	bad := map[string]any{"url": "http://127.0.0.1:1/hook", "body_template": `not json {{.Count}}`}
	_, err := (webhookChannel{}).Send(context.Background(), bad, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("un resultado que no es JSON debería ser un fallo permanente, se obtuvo %v", err)
	}
	if !strings.Contains(err.Error(), "JSON válido") {
		t.Errorf("el mensaje de error debería indicar que es un problema de JSON, se obtuvo %v", err)
	}
}
