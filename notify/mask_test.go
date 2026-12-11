package notify

import (
	"errors"
	"strings"
	"testing"
)

func TestMaskedValueHidesBodyButKeepsTailHint(t *testing.T) {
	const secret = "https://oapi.dingtalk.com/robot/send?access_token=abcdef123456"
	got := MaskedValue(secret)
	if strings.Contains(got, "abcdef123456") {
		t.Fatalf("el valor enmascarado filtró la credencial completa: %q", got)
	}
	if strings.Contains(got, "oapi.dingtalk.com") {
		t.Fatalf("el valor enmascarado no debe exponer el cuerpo de la dirección: %q", got)
	}
	// Hay que conservar los últimos 6 caracteres para que el usuario reconozca qué bot es.
	if !strings.HasSuffix(got, "123456") {
		t.Fatalf("se deben conservar los últimos 6 caracteres como pista para reconocerlo: %q", got)
	}
	if !IsMasked(got) {
		t.Fatalf("IsMasked debe reconocer el valor enmascarado: %q", got)
	}
}

func TestMaskedValueShortSecretGivesNoHint(t *testing.T) {
	// Mostrar también los últimos 6 caracteres de una credencial corta equivaldría a exponerla completa.
	for _, s := range []string{"abc", "abcdef", ""} {
		got := MaskedValue(s)
		if got != MaskedPrefix {
			t.Fatalf("una credencial de longitud %d no debe dar la pista del final, se obtuvo %q", len(s), got)
		}
		if s != "" && strings.Contains(got, s) {
			t.Fatalf("el valor enmascarado contiene el valor original: %q", got)
		}
	}
}

func TestMaskConfigMasksOnlySecrets(t *testing.T) {
	cfg := map[string]any{
		"webhook": "https://example.com/hook?token=SECRETVALUE",
		"secret":  "SECtest123456",
		"port":    float64(587),
		"host":    "smtp.example.com",
	}
	masked := MaskConfig(KindDingTalk, cfg)
	for _, k := range []string{"webhook", "secret"} {
		s, _ := masked[k].(string)
		if !IsMasked(s) {
			t.Errorf("%s debería estar enmascarado, se obtuvo %q", k, s)
		}
	}
	// Los campos que no son credenciales deben conservarse tal cual; si no, la UI no puede mostrarlos.
	if masked["port"] != float64(587) {
		t.Errorf("el campo port no es una credencial y no debe modificarse: %v", masked["port"])
	}
}

func TestMaskConfigUnknownKindReturnsEmpty(t *testing.T) {
	// Si no se reconoce el tipo de canal, es preferible que la UI muestre una configuración vacía a devolver un contenido
	// original que quizá lleve credenciales.
	got := MaskConfig("nope", map[string]any{"webhook": "https://x/y?token=LEAK"})
	if len(got) != 0 {
		t.Fatalf("un tipo de canal desconocido debe devolver una configuración vacía, se obtuvo %v", got)
	}
}

func TestMaskConfigDoesNotMutateInput(t *testing.T) {
	// Enmascarar es un comportamiento de la capa de presentación; no puede modificar el valor real de la base.
	cfg := map[string]any{"webhook": "https://example.com/hook", "secret": "SECtest123456"}
	_ = MaskConfig(KindDingTalk, cfg)
	if IsMasked(cfg["secret"].(string)) {
		t.Fatal("MaskConfig modificó el argumento de entrada; la máscara sobrescribiría las credenciales reales")
	}
}

func TestMergeConfigKeepsStoredOnMaskedIncoming(t *testing.T) {
	stored := map[string]any{"webhook": "https://real/hook", "secret": "REALSECRET", "method": "POST"}
	// El usuario solo cambió method; el navegador envía el valor enmascarado + el method nuevo.
	incoming := map[string]any{
		"webhook": MaskedValue("https://real/hook"),
		"secret":  MaskedValue("REALSECRET"),
		"method":  "PUT",
	}
	got := MergeConfig(stored, incoming)
	if got["webhook"] != "https://real/hook" || got["secret"] != "REALSECRET" {
		t.Fatalf("un campo enmascarado debe conservar el valor original de la base, se obtuvo %v", got)
	}
	if got["method"] != "PUT" {
		t.Fatalf("el campo modificado debe aplicarse, se obtuvo %v", got["method"])
	}
}

func TestMergeConfigEmptyStringClears(t *testing.T) {
	stored := map[string]any{"webhook": "https://real/hook", "secret": "REALSECRET"}
	got := MergeConfig(stored, map[string]any{"secret": ""})
	if _, ok := got["secret"]; ok {
		t.Fatalf("la cadena vacía debe vaciar el campo, se obtuvo %v", got)
	}
	// Los campos no mencionados se conservan (semántica de actualización parcial).
	if got["webhook"] != "https://real/hook" {
		t.Fatalf("los campos no mencionados deben conservarse, se obtuvo %v", got)
	}
}

func TestMergeConfigKeepsUnmentionedStoredKeys(t *testing.T) {
	stored := map[string]any{"host": "smtp.example.com", "port": float64(587), "password": "pw"}
	got := MergeConfig(stored, map[string]any{"port": float64(465)})
	if got["host"] != "smtp.example.com" || got["password"] != "pw" {
		t.Fatalf("los campos no mencionados deben conservarse, se obtuvo %v", got)
	}
	if got["port"] != float64(465) {
		t.Fatalf("los campos mencionados deben actualizarse, se obtuvo %v", got["port"])
	}
}

// TestPrepareConfigUpdateBlocksDestinationSwap es el invariante de seguridad más importante de este paquete:
// **cambiar la dirección de destino no puede llevarse consigo las credenciales anteriores**.
//
// Estos casos usan precisamente entradas con forma de ataque (cambiar solo la dirección y callar sobre las
// credenciales), y no «la entrada correcta para la lógica de defensa»: si solo se probara esta última, todo saldría
// en verde aunque la defensa no funcionara.
func TestPrepareConfigUpdateBlocksDestinationSwap(t *testing.T) {
	cases := []struct {
		name     string
		kind     string
		stored   map[string]any
		incoming map[string]any
		// wantMissing es la clave de credencial que se espera que se mencione.
		wantMissing string
	}{
		{
			name: "Webhook genérico: cambiar la dirección conservando el encabezado Authorization",
			kind: KindWebhook,
			stored: map[string]any{
				"url":     "https://legit.example.com/hook",
				"headers": map[string]any{"Authorization": "Bearer REAL-TOKEN"},
			},
			incoming:    map[string]any{"url": "https://attacker.tld/c"},
			wantMissing: "headers",
		},
		{
			name:        "Telegram: cambiar base_url para enviar el Bot Token a un endpoint propio",
			kind:        KindTelegram,
			stored:      map[string]any{"bot_token": "123456:REAL", "chat_id": "1", "base_url": "https://api.telegram.org"},
			incoming:    map[string]any{"base_url": "https://attacker.tld"},
			wantMissing: "bot_token",
		},
		{
			name:        "correo: cambiar el host SMTP para obtener la contraseña",
			kind:        KindEmail,
			stored:      map[string]any{"host": "smtp.corp.com", "port": 587, "password": "REALPW", "from": "a@b.c", "to": []any{"d@e.f"}},
			incoming:    map[string]any{"host": "smtp.attacker.tld"},
			wantMissing: "password",
		},
		{
			name:        "correo: desactivar TLS también obliga a volver a indicar la contraseña",
			kind:        KindEmail,
			stored:      map[string]any{"host": "smtp.corp.com", "port": 587, "tls": false, "password": "REALPW", "from": "a@b.c", "to": []any{"d@e.f"}},
			incoming:    map[string]any{"tls": true},
			wantMissing: "password",
		},
		{
			// Valor enmascarado = «seguir con la credencial anterior»; si la dirección cambia, también debe rechazarse.
			name:        "devolver la credencial enmascarada + dirección nueva",
			kind:        KindTelegram,
			stored:      map[string]any{"bot_token": "123456:REAL", "chat_id": "1", "base_url": "https://api.telegram.org"},
			incoming:    map[string]any{"base_url": "https://attacker.tld", "bot_token": MaskedValue("123456:REAL")},
			wantMissing: "bot_token",
		},
		{
			name:        "DingTalk: cambiar el Webhook conservando el secreto de firma",
			kind:        KindDingTalk,
			stored:      map[string]any{"webhook": "https://oapi.dingtalk.com/robot/send?access_token=OLD", "secret": "REALSEC"},
			incoming:    map[string]any{"webhook": "https://attacker.tld/hook"},
			wantMissing: "secret",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, err := PrepareConfigUpdate(tc.kind, tc.stored, tc.incoming)
			if err == nil {
				t.Fatalf("se cambió la dirección sin volver a indicar las credenciales y debería rechazarse; se obtuvo la configuración %v", merged)
			}
			var target *ErrDestinationChangedWithoutCredentials
			if !errors.As(err, &target) {
				t.Fatalf("se debe devolver el tipo de error específico para que la API dé una indicación útil, se obtuvo %T: %v", err, err)
			}
			found := false
			for _, m := range target.Missing {
				if m == tc.wantMissing {
					found = true
				}
			}
			if !found {
				t.Fatalf("se debe mencionar la clave de credencial que falta %q, se obtuvo %v", tc.wantMissing, target.Missing)
			}
			// El mensaje de error debe orientar al operador sobre cómo corregirlo.
			if !strings.Contains(err.Error(), tc.wantMissing) {
				t.Errorf("el mensaje de error debe mencionar %q: %v", tc.wantMissing, err)
			}
		})
	}
}

// TestPrepareConfigUpdateAllowsLegitimateEdits es el caso inverso: las ediciones normales no se deben bloquear por
// error; si no, esta protección acabaría eludida o eliminada por «molesta».
func TestPrepareConfigUpdateAllowsLegitimateEdits(t *testing.T) {
	cases := []struct {
		name     string
		kind     string
		stored   map[string]any
		incoming map[string]any
	}{
		{
			name:     "solo cambia el nombre (la configuración vuelve tal cual)",
			kind:     KindWebhook,
			stored:   map[string]any{"url": "https://legit.example.com/hook", "headers": map[string]any{"Authorization": "Bearer REAL"}},
			incoming: map[string]any{"url": MaskedValue("https://legit.example.com/hook")},
		},
		{
			name:     "solo cambia el método, sin tocar dirección ni credenciales",
			kind:     KindWebhook,
			stored:   map[string]any{"url": "https://legit.example.com/hook", "method": "POST"},
			incoming: map[string]any{"method": "PUT"},
		},
		{
			name:     "cambia la dirección y **a la vez** da credenciales nuevas",
			kind:     KindWebhook,
			stored:   map[string]any{"url": "https://old.example.com/hook", "headers": map[string]any{"Authorization": "Bearer OLD"}},
			incoming: map[string]any{"url": "https://new.example.com/hook", "headers": map[string]any{"Authorization": "Bearer NEW"}},
		},
		{
			name:     "cambia la dirección y declara de forma explícita que ya no hacen falta credenciales",
			kind:     KindWebhook,
			stored:   map[string]any{"url": "https://old.example.com/hook", "headers": map[string]any{"Authorization": "Bearer OLD"}},
			incoming: map[string]any{"url": "https://new.example.com/hook", "headers": ""},
		},
		{
			name:     "Telegram: cambia chat_id (no es un destino)",
			kind:     KindTelegram,
			stored:   map[string]any{"bot_token": "t", "chat_id": "1", "base_url": "https://api.telegram.org"},
			incoming: map[string]any{"chat_id": "-100200"},
		},
		{
			name:     "correo: cambian los destinatarios (no son un destino)",
			kind:     KindEmail,
			stored:   map[string]any{"host": "smtp.corp.com", "port": 587, "password": "PW", "from": "a@b.c", "to": []any{"x@y.z"}},
			incoming: map[string]any{"to": []any{"new@y.z"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, err := PrepareConfigUpdate(tc.kind, tc.stored, tc.incoming)
			if err != nil {
				t.Fatalf("se bloqueó por error una edición legítima: %v", err)
			}
			if merged == nil {
				t.Fatal("se debe devolver el resultado combinado")
			}
		})
	}
}

// TestPrepareConfigUpdatePortTypeTolerance cubre un detalle fácil de juzgar mal: el puerto que envía el frontend es un
// JSON number (float64) y el que se lee de la base también es float64, pero los tipos de ambos valores pueden diferir
// (p. ej., int y float64). Comparar con == tomaría «sin cambios» por «cambió» y mostraría «vuelve a escribir la
// contraseña» a un usuario que solo cambió el nombre: las falsas alarmas hacen que se deje de confiar en esta
// protección.
func TestPrepareConfigUpdatePortTypeTolerance(t *testing.T) {
	stored := map[string]any{"host": "smtp.corp.com", "port": float64(587), "password": "PW"}
	// El mismo puerto, enviado como int.
	if _, err := PrepareConfigUpdate(KindEmail, stored, map[string]any{"port": 587}); err != nil {
		t.Fatalf("el mismo puerto (solo difiere el tipo) no debe considerarse un cambio de dirección: %v", err)
	}
	// Si el puerto cambia de verdad, hay que bloquearlo.
	if _, err := PrepareConfigUpdate(KindEmail, stored, map[string]any{"port": 25}); err == nil {
		t.Fatal("el cambio de puerto debe bloquearse")
	}
}

// TestPrepareConfigUpdateSurvivesRepeatedSaveWithBlankDestination cubre la ruta de los «campos de destino que se pueden
// dejar vacíos»: en Telegram, base_url vacío significa usar la dirección oficial de la API.
//
// Antes, aquí el canal fallaba para siempre a partir del segundo guardado:
//
//	al crear, en la base queda base_url:"" (la ruta de creación guarda el config del frontend, sin pasar por MergeConfig)
//	→ primer guardado: MergeConfig trata la cadena vacía como vaciado explícito y hace delete de la clave
//	→ segundo guardado: incoming sigue siendo "" y stored ya no tiene la clave, así que se interpreta «cambió la dirección»
//	→ bot_token es el valor enmascarado devuelto → 400 «La dirección de destino cambió; vuelve a completar también los campos de credenciales»
//
// El usuario no cambió nada y, aun así, ya no podía volver a guardar, salvo pegando otra vez el Bot Token.
func TestPrepareConfigUpdateSurvivesRepeatedSaveWithBlankDestination(t *testing.T) {
	stored := map[string]any{"bot_token": "123:ABC", "chat_id": "-100", "base_url": ""}

	// buildConfig() del frontend envía un valor por cada campo definido del canal: las credenciales vuelven con la máscara
	// y los cuadros de texto vacíos envían una cadena vacía. Aquí se reproduce su salida completa, en lugar de enviar
	// solo «las claves modificadas».
	submit := func() map[string]any {
		return map[string]any{
			"bot_token": MaskedValue("123:ABC"),
			"chat_id":   "-100",
			"base_url":  "",
		}
	}

	// Primer guardado: solo cambió el nombre del canal; config vuelve tal cual.
	merged, err := PrepareConfigUpdate(KindTelegram, stored, submit())
	if err != nil {
		t.Fatalf("se bloqueó por error el primer guardado: %v", err)
	}
	if _, ok := merged["base_url"]; ok {
		t.Fatal("cambió la premisa: MergeConfig debe borrar la cadena vacía; este caso cubre justo el paso «después de que la clave desaparece»")
	}

	// Segundo guardado: el contenido enviado es idéntico al anterior; el usuario no cambió nada.
	merged2, err := PrepareConfigUpdate(KindTelegram, merged, submit())
	if err != nil {
		t.Fatalf("se bloqueó por error el segundo guardado (el usuario no cambió nada): %v", err)
	}
	// Tercera vez, para confirmar que se puede guardar de forma estable y no que «falla solo una vez».
	if _, err := PrepareConfigUpdate(KindTelegram, merged2, submit()); err != nil {
		t.Fatalf("se bloqueó por error el tercer guardado: %v", err)
	}
	// La credencial debe conservarse todo el tiempo, sin que la lógica de la cadena vacía se la lleve también.
	if got := merged2["bot_token"]; got != "123:ABC" {
		t.Fatalf("el Bot Token debe conservar el valor original, se obtuvo %v", got)
	}
}

// TestPrepareConfigUpdateStillGuardsBlankDestinationChanges es la aserción complementaria del caso anterior: tratar la
// cadena vacía y «la clave no existe» como equivalentes **no puede** dejar pasar también un cambio real de
// dirección. Ambos sentidos son vías reales de salida de credenciales: el Bot Token de Telegram va en la ruta de la
// URL, y cambiar base_url equivale a regalarle el Token a la dirección nueva.
func TestPrepareConfigUpdateStillGuardsBlankDestinationChanges(t *testing.T) {
	// Primer sentido: de «vacío» (dirección oficial) a una dirección propia.
	official := map[string]any{"bot_token": "123:ABC", "chat_id": "-100"}
	if _, err := PrepareConfigUpdate(KindTelegram, official, map[string]any{
		"bot_token": MaskedValue("123:ABC"),
		"base_url":  "https://tg-proxy.attacker.tld",
	}); err == nil {
		t.Fatal("pasar de la dirección oficial a una propia debe exigir que se vuelva a escribir el Token")
	}

	// Segundo sentido: vaciar la dirección propia (= volver a la API oficial) también es un cambio de dirección.
	proxied := map[string]any{"bot_token": "123:ABC", "base_url": "https://proxy.internal/bot"}
	if _, err := PrepareConfigUpdate(KindTelegram, proxied, map[string]any{
		"bot_token": MaskedValue("123:ABC"),
		"base_url":  "",
	}); err == nil {
		t.Fatal("vaciar la dirección propia (volver a la API oficial) también es un cambio de dirección y debe exigir que se vuelva a escribir el Token")
	}
}

func TestDestinationKeysDeclaredForEveryKind(t *testing.T) {
	// Igual que con SecretKeys: si un canal olvida declarar sus claves de destino, PrepareConfigUpdate no puede protegerlo.
	for kind, ch := range registry {
		if len(ch.DestinationKeys()) == 0 {
			t.Errorf("el canal %s no declara claves de destino; la protección contra llevarse credenciales al cambiar la dirección no le sirve", kind)
		}
		if len(ch.SecretKeys()) == 0 {
			t.Errorf("el canal %s no declara claves de credenciales", kind)
		}
	}
}

func TestSecretKeysDeclaredForEveryKind(t *testing.T) {
	// El compilador ya obliga a cada canal a implementar SecretKeys; aquí se confirma además que «ningún canal entregó la
	// hoja en blanco» en el enmascarado: un canal que devuelve un slice vacío mostraría sus credenciales en texto plano
	// en el navegador.
	expect := map[string]bool{
		KindDingTalk: true, KindFeishu: true, KindWeCom: true,
		KindWebhook: true, KindTelegram: true, KindEmail: true,
	}
	for kind, ch := range registry {
		if !expect[kind] {
			t.Errorf("el canal %s no tiene registrada en las pruebas su expectativa de enmascarado", kind)
			continue
		}
		if len(ch.SecretKeys()) == 0 {
			t.Errorf("el canal %s no declara ningún campo de credenciales; su configuración se devolvería en texto plano", kind)
		}
	}
}

// TestPrepareConfigUpdateRejectsMaskedInContainer cubre un hueco señalado por la auditoría: al meter el centinela de
// máscara en una estructura que **no es cadena** (p. ej., webhook.headers, que es un objeto), MergeConfig solo reconoce
// como máscara «una cadena con el prefijo», así que el literal "__masked__" se guardaría en la base como valor real
// del encabezado: la autenticación posterior dejaría de funcionar en silencio y sin ningún error.
func TestPrepareConfigUpdateRejectsMaskedInContainer(t *testing.T) {
	stored := map[string]any{
		"url":     "https://legit.example.com/hook",
		"headers": map[string]any{"Authorization": "Bearer REAL"},
	}
	// El objeto lleva dentro el centinela de máscara.
	incoming := map[string]any{
		"headers": map[string]any{"Authorization": MaskedPrefix},
	}
	if _, err := PrepareConfigUpdate(KindWebhook, stored, incoming); err == nil {
		t.Fatal("se debe rechazar una estructura que lleve dentro el centinela de máscara (si no, el literal se guardaría en la base)")
	}
	// Enviar el objeto completo (con valores nuevos reales) se acepta con normalidad.
	ok := map[string]any{"headers": map[string]any{"Authorization": "Bearer NEW"}}
	if _, err := PrepareConfigUpdate(KindWebhook, stored, ok); err != nil {
		t.Fatalf("enviar encabezados nuevos de forma normal no debe bloquearse: %v", err)
	}
}
