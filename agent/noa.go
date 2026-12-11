package agent

import (
	"log"
	"path/filepath"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/noaadapter"
)

// noaWarn devuelve un destino de diagnósticos que etiqueta con la sesión los mensajes no fatales de
// noa y los envía al logger del paquete (los agentes no tienen uno por instancia).
func noaWarn(session string) func(string) {
	return func(msg string) { log.Printf("[noa] %s: %s", session, msg) }
}

// noa es el mecanismo de «compresión de contexto dirigida por el modelo» que introdujo norma v0.4.0;
// es una función experimental de la plataforma que el usuario activa o desactiva en los ajustes del
// sistema. Es mutuamente excluyente con la compaction integrada: noaadapter.Enable es la única entrada
// y conecta de una vez el gestor que toma control del contexto (Compactor), la herramienta Compress y
// tres segmentos de prompt permanentes; no llamar a Enable equivale a tenerlo desactivado (la
// compaction integrada sigue funcionando normalmente). El interruptor lo resuelve el noaEnabledFn
// inyectado en cada agente y se lee una vez por ejecución, así que el cambio solo afecta a las
// ejecuciones que empiecen después, sin reconstruir el agente.

// enableNoa conecta noa a opts cuando el resolvedor indica que está activado. archiveRoot es el
// directorio base donde se conserva el texto original comprimido (se toma el workDir global; todos los
// agentes quedan bajo <workDir>/noa, sin dispersarse por directorios de tarea/intención) y sessionID da
// nombre a su subdirectorio de archivado (es único globalmente, por lo que no hay conflictos dentro del
// mismo directorio base).
//
// noa es una función experimental: si falla la conexión, no debe interrumpir una tarea real. Ante un
// error, lo informa con onWarn y vuelve a la compresión integrada. Cuando se activa con éxito, limpia
// opts.Compaction para evitar que agentcore advierta de que «hay dos gestores de contexto definidos a
// la vez».
func enableNoa(opts *agentcore.Options, enabled func() bool, archiveRoot, sessionID string, onWarn func(string)) {
	if enabled == nil || !enabled() {
		return
	}
	if opts.OnWarn == nil {
		opts.OnWarn = onWarn
	}
	if err := noaadapter.Enable(opts, noaadapter.Options{
		ArchiveBaseDir: filepath.Join(archiveRoot, "noa"),
		SessionID:      sessionID,
		OnWarn:         onWarn,
	}); err != nil {
		if onWarn != nil {
			onWarn("no se pudo activar la compresión de noa; se vuelve a la compresión integrada:" + err.Error())
		}
		return
	}
	// Compactor tiene prioridad sobre Compaction, pero si ambos coexisten agentcore advierte cada vez; se
	// limpia explícitamente.
	opts.Compaction = nil
}
