package notify

import (
	"net/url"
	"testing"
	"time"
)

// Los valores de referencia de las firmas se calcularon de forma independiente con OpenSSL, no con la implementación de
// este paquete; si no, solo se demostraría que «el código no cambió», no que «el algoritmo es correcto».
//
//	TS=1700000000000, SECRET=SECtest123
//	DingTalk: printf '%s\n%s' "$TS" "$SECRET" | openssl dgst -sha256 -hmac "$SECRET" -binary | openssl base64 -A
//	      -> w3RMHXzixTMdzr8OHJUmVLS4IoPJVdu+Ut1LE48MePE=
//	Feishu: printf '' | openssl dgst -sha256 -hmac "$(printf '%s\n%s' "$TS" "$SECRET")" -binary | openssl base64 -A
//	      -> Hd4xFWQU6R6ad4nzy4ETIznzlqebqH7xcTFVmONTudo=
const (
	signTestTSMillis = int64(1700000000000)
	signTestSecret   = "SECtest123"
	dingTalkExpected = "w3RMHXzixTMdzr8OHJUmVLS4IoPJVdu+Ut1LE48MePE="
	feishuExpected   = "Hd4xFWQU6R6ad4nzy4ETIznzlqebqH7xcTFVmONTudo="
)

func TestDingTalkSignMatchesReference(t *testing.T) {
	got, err := dingTalkSignedURL("https://oapi.dingtalk.com/robot/send?access_token=tok", signTestSecret, time.UnixMilli(signTestTSMillis))
	if err != nil {
		t.Fatalf("falló la firma: %v", err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("la dirección generada no se puede interpretar: %v", err)
	}
	q := u.Query()
	if q.Get("sign") != dingTalkExpected {
		t.Errorf("la firma no coincide\nse esperaba %s\nse obtuvo %s", dingTalkExpected, q.Get("sign"))
	}
	if q.Get("timestamp") != "1700000000000" {
		t.Errorf("la marca de tiempo debe estar en milisegundos e ir tal cual, se obtuvo %q", q.Get("timestamp"))
	}
	// La firma no puede sobrescribir los parámetros de query que ya existían (access_token).
	if q.Get("access_token") != "tok" {
		t.Errorf("se perdieron los parámetros de query originales, se obtuvo %q", q.Get("access_token"))
	}
}

func TestFeishuSignMatchesReference(t *testing.T) {
	got := feishuSign("1700000000000", signTestSecret)
	if got != feishuExpected {
		t.Errorf("la firma no coincide\nse esperaba %s\nse obtuvo %s", feishuExpected, got)
	}
}

// TestSignAlgorithmsDiffer fija la diferencia entre los dos algoritmos. Tienen justo los parámetros en orden inverso
// (DingTalk key=secret, Feishu key=cadena a firmar); copiar el del otro hace que la verificación falle siempre.
// Este caso garantiza que una refactorización futura no los una en una misma función.
func TestSignAlgorithmsDiffer(t *testing.T) {
	ts := "1700000000000"
	dingURL, err := dingTalkSignedURL("https://example.com/hook", signTestSecret, time.UnixMilli(signTestTSMillis))
	if err != nil {
		t.Fatal(err)
	}
	dq, _ := url.Parse(dingURL)
	if dq.Query().Get("sign") == feishuSign(ts, signTestSecret) {
		t.Fatal("las firmas de DingTalk y Feishu son iguales: uno de los dos algoritmos está mal implementado")
	}
}

func TestDingTalkNoSecretLeavesURLUntouched(t *testing.T) {
	// Bot sin firma activada: no se pueden agregar de la nada los parámetros timestamp/sign.
	const hook = "https://oapi.dingtalk.com/robot/send?access_token=tok"
	got, err := dingTalkSignedURL(hook, "", time.UnixMilli(signTestTSMillis))
	if err != nil {
		t.Fatal(err)
	}
	if got != hook {
		t.Fatalf("sin secret configurado la dirección no debe cambiar, se obtuvo %q", got)
	}
}

func TestValidateHTTPURL(t *testing.T) {
	ok := []string{"https://example.com/hook", "http://10.0.0.1:8080/x?y=1"}
	for _, s := range ok {
		if err := validateHTTPURL(s); err != nil {
			t.Errorf("%q debería aceptarse: %v", s, err)
		}
	}
	// file:// y similares no deben permitirse: la forma en que http.Client los trata queda fuera de lo previsto.
	bad := []string{"", "file:///etc/passwd", "ftp://example.com", "https://", "gopher://x"}
	for _, s := range bad {
		if err := validateHTTPURL(s); err == nil {
			t.Errorf("%q debería rechazarse", s)
		}
	}
}
