package server

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Autumn-27/artex/selfupdate"
)

// releaseCache es la capa que protege la cuota de GitHub: la API sin autenticación solo permite 60 solicitudes
// por hora y por IP, y el aviso de «nueva versión disponible» de la barra superior consulta en cada carga completa
// de la página. Si la caché dejara de funcionar, bastaría con abrir varias pestañas para agotar la cuota, y
// después no se podría consultar justo cuando se quiera actualizar.

func newTestCache(fetch func(context.Context, *http.Client) (*selfupdate.Release, error)) *releaseCache {
	return &releaseCache{fetch: fetch}
}

func TestReleaseCacheServesFromCache(t *testing.T) {
	calls := 0
	c := newTestCache(func(context.Context, *http.Client) (*selfupdate.Release, error) {
		calls++
		return &selfupdate.Release{TagName: "v0.3.8"}, nil
	})

	for range 5 {
		rel, err := c.get(t.Context(), nil, false)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if rel.TagName != "v0.3.8" {
			t.Fatalf("TagName = %q", rel.TagName)
		}
	}
	if calls != 1 {
		t.Errorf("5 consultas deberían ir al origen solo 1 vez, fueron %d", calls)
	}
}

func TestReleaseCacheForceBypasses(t *testing.T) {
	calls := 0
	c := newTestCache(func(context.Context, *http.Client) (*selfupdate.Release, error) {
		calls++
		return &selfupdate.Release{TagName: "v0.3.8"}, nil
	})

	if _, err := c.get(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	// Al pulsar «Buscar actualizaciones» el usuario debe obtener el resultado en tiempo real; si no, una versión recién publicada no se vería hasta que venciera la caché.
	if _, err := c.get(t.Context(), nil, true); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("force debería saltarse la caché; se esperaban 2 consultas al origen, fueron %d", calls)
	}
}

func TestReleaseCacheExpiresAfterTTL(t *testing.T) {
	calls := 0
	c := newTestCache(func(context.Context, *http.Client) (*selfupdate.Release, error) {
		calls++
		return &selfupdate.Release{TagName: "v0.3.8"}, nil
	})

	if _, err := c.get(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	// Atrasa la hora de guardado hasta que esté recién vencida, para simular que se cumplió el TTL.
	c.at = time.Now().Add(-releaseTTL - time.Second)
	if _, err := c.get(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("al vencer el TTL debería consultar de nuevo el origen; se esperaban 2, fueron %d", calls)
	}
}

func TestReleaseCacheUsesShorterTTLForErrors(t *testing.T) {
	calls := 0
	c := newTestCache(func(context.Context, *http.Client) (*selfupdate.Release, error) {
		calls++
		return nil, errors.New("github no disponible")
	})

	if _, err := c.get(t.Context(), nil, false); err == nil {
		t.Fatal("se esperaba un error")
	}
	// Los fallos también deben guardarse en caché un rato; si no, cuando GitHub no está disponible cada carga de página esperaría en vano hasta agotar el tiempo límite.
	if _, err := c.get(t.Context(), nil, false); err == nil {
		t.Fatal("se esperaba un error")
	}
	if calls != 1 {
		t.Errorf("el error debería guardarse en caché poco tiempo; se esperaba 1 consulta al origen, fueron %d", calls)
	}

	// Pero el TTL de los errores debe ser claramente más corto que el de los éxitos, para recuperarse pronto al volver la red.
	if releaseErrTTL >= releaseTTL {
		t.Fatalf("el TTL de error (%v) debe ser más corto que el de éxito (%v)", releaseErrTTL, releaseTTL)
	}
	c.at = time.Now().Add(-releaseErrTTL - time.Second)
	if _, err := c.get(t.Context(), nil, false); err == nil {
		t.Fatal("se esperaba un error")
	}
	if calls != 2 {
		t.Errorf("al vencer el TTL de error debería reintentar; se esperaban 2, fueron %d", calls)
	}
}

func TestReleaseCacheDoesNotPoisonOnCallerCancel(t *testing.T) {
	good := &selfupdate.Release{TagName: "v0.3.8"}
	c := newTestCache(func(ctx context.Context, _ *http.Client) (*selfupdate.Release, error) {
		return good, nil
	})
	if _, err := c.get(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}

	// Cuando un visitante cierra la pestaña, la solicitud se cancela. Eso no significa que GitHub tenga un problema, y
	// nunca se debe guardar «cancelado» en la caché: durante los siguientes 30 minutos todos los visitantes recibirían
	// un error sin explicación.
	c.fetch = func(ctx context.Context, _ *http.Client) (*selfupdate.Release, error) {
		return nil, ctx.Err()
	}
	c.at = time.Now().Add(-releaseTTL - time.Second) // vence la caché para obligarla a consultar el origen

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.get(ctx, nil, false); err == nil {
		t.Fatal("si quien llama ya canceló, debería recibir el error tal cual")
	}

	// Invariante clave: la consulta cancelada no deja ningún rastro; la caché no contiene el error «cancelado»
	// y conserva el último resultado bueno.
	if c.err != nil {
		t.Fatalf("el error de cancelación no debería guardarse en la caché, se obtuvo %v", c.err)
	}
	if c.rel == nil || c.rel.TagName != "v0.3.8" {
		t.Fatalf("la caché debería conservar el último resultado bueno, se obtuvo %+v", c.rel)
	}

	// Aquella cancelación no aportó datos nuevos, así que el siguiente visitante debe volver a consultar el origen,
	// y puede obtener el resultado con normalidad, sin verse afectado por la cancelación anterior.
	c.fetch = func(context.Context, *http.Client) (*selfupdate.Release, error) {
		return good, nil
	}
	rel, err := c.get(t.Context(), nil, false)
	if err != nil {
		t.Fatalf("una solicitud normal posterior a la cancelación no debería dar error: %v", err)
	}
	if rel == nil || rel.TagName != "v0.3.8" {
		t.Fatalf("debería obtenerse el resultado normal, se obtuvo %+v", rel)
	}
}
