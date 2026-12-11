package server

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/mcphttp"
	"github.com/Autumn-27/norma/mcp"
	actool "github.com/Autumn-27/norma/tool"
)

// mcpClient es la superficie común de un servidor MCP conectado (stdio, Streamable HTTP o el SSE antiguo),
// para que tools/list y la limpieza se manejen de manera uniforme sin importar el transporte.
type mcpClient interface {
	Tools(context.Context) ([]actool.CoreTool, error)
	Close() error
}

// connectMCP se conecta a un servidor MCP según su transporte. Quien llama debe hacer Close del cliente.
func connectMCP(ctx context.Context, m *db.MCPServer) (mcpClient, error) {
	switch m.Transport {
	case "stdio":
		if m.Command == "" {
			return nil, fmt.Errorf("El transporte stdio no tiene un comando")
		}
		return mcp.NewStdioClient(ctx, m.Name, m.Command, jsonStrMap(m.Env), jsonStrSlice(m.Args)...)
	case "http":
		if m.URL == "" {
			return nil, fmt.Errorf("El transporte http no tiene una URL")
		}
		// el map env también sirve como encabezados HTTP (p. ej., Authorization).
		return mcphttp.New(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
	case "sse":
		if m.URL == "" {
			return nil, fmt.Errorf("El transporte sse no tiene una URL")
		}
		return mcphttp.NewSSE(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
	default:
		return nil, fmt.Errorf("Tipo de transporte desconocido %q", m.Transport)
	}
}

// discoverAndCacheMCP se conecta a un MCP, lista sus herramientas y guarda los nombres en mcp_tools_cache
// para que la interfaz los muestre sin una conexión activa.
func (s *Server) discoverAndCacheMCP(ctx context.Context, m *db.MCPServer) error {
	cl, err := connectMCP(ctx, m)
	if err != nil {
		return err
	}
	defer cl.Close()
	ts, err := cl.Tools(ctx)
	if err != nil {
		return err
	}
	tools := make([]db.MCPTool, 0, len(ts))
	for _, t := range ts {
		tools = append(tools, db.MCPTool{Name: t.Name(), Description: t.Description()})
	}
	if err := s.m.pg.SaveMCPTools(m.ID, tools); err != nil {
		return err
	}
	log.Printf("[mcp] %s: se descubrieron %d herramientas y se guardaron en caché", m.Name, len(tools))
	return nil
}

// discoverEmptyMCPsOnStartup llena la caché de herramientas de los MCP habilitados que todavía no tienen una
// (en particular, el MCP de navegador sembrado en la primera ejecución). Corre de forma secuencial en una sola
// goroutine para no lanzar nunca muchos servidores stdio (npx) a la vez, y nunca bloquea el arranque. Es de
// mejor esfuerzo: un fallo deja la caché vacía para reintentar en el próximo arranque.
func (s *Server) discoverEmptyMCPsOnStartup() {
	servers, err := s.m.pg.ListMCP()
	if err != nil {
		log.Printf("[mcp] descubrimiento automático al iniciar: falló la lectura de la lista: %v", err)
		return
	}
	for _, m := range servers {
		if !m.Enabled || len(m.Tools) > 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
		if err := s.discoverAndCacheMCP(ctx, m); err != nil {
			log.Printf("[mcp] descubrimiento automático al iniciar: falló %s: %v", m.Name, err)
		}
		cancel()
	}
}
