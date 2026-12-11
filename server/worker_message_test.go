package server

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Tras rediseñar los mensajes al worker, la vía de los mensajes humanos ya no pasa por
// ControlWork con la acción "intervene": ejecuta la intención en una goroutine dedicada
// (runDetachedIntent) y, si hace falta, pausa con la acción "pause" normal. Se comprueba
// que ControlWork solo conozca pause|cancel, para que una llamada reintroducida con
// "intervene" falle de forma visible en vez de no hacer nada en silencio.
func TestControlWorkRejectsRemovedInterveneAction(t *testing.T) {
	e := NewEngine(nil)
	err := e.ControlWork(context.Background(), 1, "intervene")
	if err == nil || !containsUnsupported(err) {
		t.Fatalf("intervene should be unsupported, got %v", err)
	}
}

// Una solicitud de control para una intención sin trabajo activo es un conflicto, no un panic ni
// un éxito silencioso: la misma protección en la que se apoya el manejador de mensajes cuando una ejecución
// ya terminó entre la lectura de la interfaz y la solicitud.
func TestControlWorkConflictsWhenNoWorkRegistered(t *testing.T) {
	e := NewEngine(nil)
	err := e.ControlWork(context.Background(), 42, "pause")
	if !errors.Is(err, errWorkControlConflict) {
		t.Fatalf("pause with no work = %v, want errWorkControlConflict", err)
	}
}

// validWorkerMessageRequestID filtra el token de idempotencia; su juego de caracteres debe mantenerse estable
// para que siempre se acepte un UUID generado por el cliente y se rechacen los id con aspecto de inyección.
func TestValidWorkerMessageRequestID(t *testing.T) {
	ok := []string{"worker-message-abc123", "a.b:c_d-1", "550e8400-e29b-41d4-a716-446655440000"}
	for _, id := range ok {
		if !validWorkerMessageRequestID(id) {
			t.Errorf("id %q should be valid", id)
		}
	}
	bad := []string{"", "has space", "emoji😀", "slash/here", string(make([]byte, 129))}
	for _, id := range bad {
		if validWorkerMessageRequestID(id) {
			t.Errorf("id %q should be rejected", id)
		}
	}
}

func containsUnsupported(err error) bool {
	return err != nil && !errors.Is(err, errWorkControlConflict) &&
		strings.Contains(err.Error(), "unsupported work action")
}
