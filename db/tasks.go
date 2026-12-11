package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Task es una fila del registro de tareas (1:1 con una exploración).
type Task struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"` // nombre opcional de la tarea; vacío=sin nombre
	CategoryID    *int64     `json:"category_id,omitempty"`
	CategoryName  string     `json:"category_name,omitempty"`
	Pinned        bool       `json:"pinned"`
	PinnedAt      *time.Time `json:"pinned_at,omitempty"`
	Description   string     `json:"description"`
	Goal          string     `json:"goal"`
	ExplorationID int64      `json:"exploration_id"`
	Status        string     `json:"status"`
	Paused        bool       `json:"paused"`
	Queued        bool       `json:"queued"`
	QueuedAt      *time.Time `json:"queued_at,omitempty"`
	QueueMode     string     `json:"queue_mode,omitempty"`
	LLMProfileID  *int64     `json:"llm_profile_id,omitempty"`
	// Cadena ordenada de LLM a nivel de tarea. LLMProfileID sigue siendo el alias de compatibilidad
	// de ActiveLLMProfileID mientras clientes antiguos de la API sigan enviando un solo id de perfil.
	LLMProfileIDs      []int64    `json:"llm_profile_ids,omitempty"`
	ActiveLLMProfileID *int64     `json:"active_llm_profile_id,omitempty"`
	LLMChainRevision   int64      `json:"-"`
	LLMFailoverState   string     `json:"llm_failover_state,omitempty"`
	LLMFailoverReason  string     `json:"llm_failover_reason,omitempty"`
	SourceTaskIDs      []int64    `json:"source_task_ids,omitempty"`
	CompanyIDs         []int64    `json:"company_ids,omitempty"`
	ParentRef          string     `json:"parent_ref,omitempty"` // id de la tarea padre (registrado por el spawn de la orquestación; vacío=nivel superior)
	CreatedAt          time.Time  `json:"created_at"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"` // momento en que entró en estado terminal (done/failed/timeout); nil si no es terminal
	// Tiempo límite a nivel de tarea.
	TimeoutSeconds int        `json:"timeout_seconds"`        // 0=sin límite de tiempo
	FirstRunAt     *time.Time `json:"first_run_at,omitempty"` // momento en que empezó a ejecutarse realmente por primera vez (no created_at); nil=aún no se ejecutó
	DeadlineAt     *time.Time `json:"deadline_at,omitempty"`  // = first_run_at + timeout_seconds; nil=sin límite o sin ejecutar
	// Intervalo de activación del latido del planner (segundos): si pasa este valor desde el fin de la ronda de
	// plan anterior/el inicio de la tarea sin ninguna activación → se activa una ronda.
	// Mínimo=predeterminado=300 (5min); todo valor menor se eleva a 300 (se normaliza en CreateTask).
	PlanHeartbeatSeconds int `json:"plan_heartbeat_seconds"`
	// CoverageEnabled es el interruptor general de la «función de cobertura de activos» (true por defecto).
	// Con false: no se calcula ni se muestra la cobertura de pruebas, no se acumula task_scope automáticamente
	// (source=auto), no se habilitan add_task_scope/list_untested_assets para el agente y no se inyecta el
	// bloque coverage en el panorama de la situación (el campo scope sí se conserva). La asociación con
	// empresas (task_scope kind=company) es ajena a este interruptor y nunca se ve afectada. Ver
	// db/task_scope.go.
	CoverageEnabled bool `json:"coverage_enabled"`
}

// TaskDeleteResult informa la limpieza opcional de datos relacionados realizada en la misma
// transacción que el borrado de la tarea/exploración.
type TaskDeleteResult struct {
	AssetsDeleted     int64
	AssetsDetached    int64
	FindingsDeleted   int64
	LLMRecordsDeleted int64
}

// TaskDeletePreparation se produce dentro de la transacción de borrado de PostgreSQL
// después de excluir a quienes escriben activos y anclajes. Los callbacks Prepare pueden usar
// TrafficHosts para preparar un borrado de tráfico externo antes de que PostgreSQL confirme.
type TaskDeletePreparation struct {
	ExplorationID int64
	TrafficHosts  []string
}

// IsTerminal indica si el estado de una tarea es terminal (finalizado).
// Fuente única de verdad; reemplaza las comprobaciones de done/failed escritas a mano por todas partes.
func IsTerminal(status string) bool {
	return status == "done" || status == "failed" || status == "timeout"
}

// CreateTask crea una exploración + una tarea en una sola transacción y devuelve la tarea.
// timeoutSeconds es el presupuesto de tiempo real a nivel de tarea (0 = sin límite de tiempo); deadline_at
// se registra más tarde, en la primera ejecución real (ver engine), no aquí.
// MinPlanHeartbeatSeconds es el mínimo del intervalo de latido del planner = predeterminado = 10min.
// Todo valor menor (incluidos el 0 por omisión / los negativos / los valores pequeños mal configurados) se
// eleva a 10min, para no saturar al planner.
const MinPlanHeartbeatSeconds = 600

// MaxTaskSourceCount limita la cantidad de contexto heredado vivo que una tarea puede
// incorporar en cada prompt del planner/agente principal. La herencia es intencionalmente solo
// directa; mantener acotada la cantidad de orígenes también evita que una sola solicitud de creación
// multiplique sin límite las consultas de grafo y de contexto de activos.
const MaxTaskSourceCount = 8

// MaxTaskCompanyCount limita la cantidad de alcances de activos de empresa vinculados a una
// tarea. Los alcances de empresa son contexto del prompt, y los activos que tienen atribuidos en ese
// momento se capturan en la tarea al crearla.
const MaxTaskCompanyCount = 32

const taskCompanyAssetSource = "company"

var (
	ErrTaskCompanyIDsInvalid = errors.New("invalid task company ids")
	ErrTaskCompanyNotFound   = errors.New("task company not found")
)

// NormalizeTaskCompanyIDs valida los ID y elimina los duplicados conservando
// el orden de primera aparición del usuario.
func NormalizeTaskCompanyIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, min(len(ids), MaxTaskCompanyCount))
	normalized := make([]int64, 0, min(len(ids), MaxTaskCompanyCount))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("%w: company id must be positive", ErrTaskCompanyIDsInvalid)
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
		if len(normalized) > MaxTaskCompanyCount {
			return nil, fmt.Errorf("%w: got more than %d unique companies", ErrTaskCompanyIDsInvalid, MaxTaskCompanyCount)
		}
	}
	return normalized, nil
}

func normalizeHeartbeat(sec int) int {
	if sec < MinPlanHeartbeatSeconds {
		return MinPlanHeartbeatSeconds
	}
	return sec
}

func (d *DB) CreateTask(description, goal string, llmProfileID *int64, timeoutSeconds, planHeartbeatSeconds int) (*Task, error) {
	var ids []int64
	if llmProfileID != nil {
		ids = []int64{*llmProfileID}
	}
	return d.CreateTaskWithOptions(description, goal, TaskCreateOptions{
		LLMProfileIDs: ids, TimeoutSeconds: timeoutSeconds, PlanHeartbeatSeconds: planHeartbeatSeconds,
	})
}

// TaskCreateOptions contiene los datos de la tarea que deben confirmarse de forma atómica
// con la fila de la tarea/exploración.
type TaskCreateOptions struct {
	Name                 string // nombre opcional de la tarea; vacío=sin nombre
	CategoryID           *int64
	SourceTaskIDs        []int64
	CompanyIDs           []int64
	LLMProfileIDs        []int64
	TimeoutSeconds       int
	PlanHeartbeatSeconds int
	// CoverageEnabled es el interruptor de la «función de cobertura de activos»; nil=activada por defecto
	// (true), para que las rutas de creación a las que no les importa (spawn de la orquestación, API antigua)
	// conserven el comportamiento original. Solo al crear la tarea desde la web se puede pasar false explícito
	// para desactivarla.
	CoverageEnabled *bool
	// InterceptRules son las reglas de intercepción de activos a nivel de tarea; al crear la tarea se escriben en
	// task_intercept_rules dentro de la misma transacción.
	InterceptRules []TaskInterceptRuleInput
}

// CreateTaskWithOptions crea en una sola transacción una exploración, una tarea, las relaciones
// directas con sus orígenes y la cadena ordenada de LLM de la tarea.
func (d *DB) CreateTaskWithOptions(description, goal string, opts TaskCreateOptions) (*Task, error) {
	if len(opts.SourceTaskIDs) > MaxTaskSourceCount {
		return nil, fmt.Errorf("too many source tasks: got %d, maximum is %d", len(opts.SourceTaskIDs), MaxTaskSourceCount)
	}
	companyIDs, err := NormalizeTaskCompanyIDs(opts.CompanyIDs)
	if err != nil {
		return nil, err
	}
	opts.CompanyIDs = companyIDs
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var expID int64
	if err := tx.QueryRow(`INSERT INTO explorations(description, goal) VALUES ($1,$2) RETURNING id`, description, goal).Scan(&expID); err != nil {
		return nil, err
	}
	// fact de origen: la raíz del grafo de exploración, un nodo KindFact (state='origin')
	// que contiene la descripción original de la tarea. Los objetivos/intenciones/hallazgos descienden de
	// él, y el activo objetivo inicial se ancla a él como linaje (el grafo de activos
	// es global y compartido, no aislado por tarea). Ser un fact (no un tipo especial 'begin') permite que
	// toda intención se conecte uniformemente a un nodo fact, incluidas las primeras.
	originPayload, _ := json.Marshal(map[string]any{
		"summary":     "Punto de partida de la tarea: " + description + "; objetivo: " + goal,
		"description": description,
		"goal":        goal,
	})
	if _, err := tx.Exec(`
INSERT INTO exploration_nodes(exploration_id, kind, payload, priority, state, origin)
VALUES ($1, 'fact', $2, 0, 'origin', 'system')`, expID, string(originPayload)); err != nil {
		return nil, err
	}
	if opts.TimeoutSeconds < 0 {
		opts.TimeoutSeconds = 0
	}
	opts.PlanHeartbeatSeconds = normalizeHeartbeat(opts.PlanHeartbeatSeconds)
	coverageEnabled := opts.CoverageEnabled == nil || *opts.CoverageEnabled
	var categoryName string
	if opts.CategoryID != nil {
		if *opts.CategoryID <= 0 {
			return nil, fmt.Errorf("%w: category id must be positive", ErrTaskCategoryInvalid)
		}
		if err := tx.QueryRow(`SELECT name FROM task_categories WHERE id=$1`, *opts.CategoryID).Scan(&categoryName); err != nil {
			if err == sql.ErrNoRows {
				return nil, ErrTaskCategoryNotFound
			}
			return nil, err
		}
	}
	var active *int64
	if len(opts.LLMProfileIDs) > 0 {
		id := opts.LLMProfileIDs[0]
		active = &id
	}
	t := &Task{
		Name: opts.Name, CategoryID: opts.CategoryID, CategoryName: categoryName,
		Description: description, Goal: goal, ExplorationID: expID,
		LLMProfileID: active, ActiveLLMProfileID: active,
		LLMProfileIDs:  append([]int64(nil), opts.LLMProfileIDs...),
		SourceTaskIDs:  append([]int64(nil), opts.SourceTaskIDs...),
		CompanyIDs:     append([]int64(nil), opts.CompanyIDs...),
		TimeoutSeconds: opts.TimeoutSeconds, PlanHeartbeatSeconds: opts.PlanHeartbeatSeconds,
		CoverageEnabled: coverageEnabled,
	}
	if err := tx.QueryRow(`
INSERT INTO tasks(name, category_id, description, goal, exploration_id, llm_profile_id, active_llm_profile_id, timeout_seconds, plan_heartbeat_seconds, coverage_enabled)
VALUES ($1,$2,$3,$4,$5,$6,$6,$7,$8,$9)
RETURNING id, status, paused, created_at`, opts.Name, opts.CategoryID, description, goal, expID, active, opts.TimeoutSeconds, opts.PlanHeartbeatSeconds, coverageEnabled).Scan(&t.ID, &t.Status, &t.Paused, &t.CreatedAt); err != nil {
		return nil, err
	}
	if err := insertTaskRelations(tx, t.ID, opts.SourceTaskIDs); err != nil {
		return nil, err
	}
	if err := insertTaskCompanies(tx, t.ID, opts.CompanyIDs); err != nil {
		return nil, err
	}
	if err := insertTaskLLMProfiles(tx, t.ID, opts.LLMProfileIDs); err != nil {
		return nil, err
	}
	if err := insertTaskInterceptRules(tx, t.ID, opts.InterceptRules); err != nil {
		return nil, err
	}
	if len(opts.LLMProfileIDs) == 0 {
		t.LLMFailoverState = "default"
	} else {
		t.LLMFailoverState = "ready"
	}
	return t, tx.Commit()
}

func insertTaskCompanies(tx *sql.Tx, taskID int64, companyIDs []int64) error {
	if len(companyIDs) == 0 {
		return nil
	}
	// Las ediciones del alcance de una empresa reconstruyen assets.company_id. Serializar la instantánea
	// tomada al crear con esas ediciones para que la tarea vea un único estado de atribución confirmado.
	if err := lockCompanyScopeMutation(tx); err != nil {
		return err
	}
	var inserted int
	err := tx.QueryRow(`
WITH requested(company_id, position) AS (
    SELECT company_id, position
    FROM unnest($2::bigint[]) WITH ORDINALITY AS requested(company_id, position)
), inserted AS (
    INSERT INTO task_scope(task_id, kind, company_id, source, reason)
    SELECT $1, 'company', companies.id, 'manual', 'Empresa vinculada al crear la tarea'
    FROM requested
    JOIN companies ON companies.id=requested.company_id
    ORDER BY requested.position
    RETURNING company_id
)
SELECT count(*) FROM inserted`, taskID, companyIDs).Scan(&inserted)
	if err != nil {
		return err
	}
	if inserted != len(companyIDs) {
		return fmt.Errorf("%w: one or more companies do not exist", ErrTaskCompanyNotFound)
	}

	// Actualizar task_ids activa sync_task_asset_links, que primero crea filas de origen
	// genéricas. Por eso el upsert de procedencia debe ejecutarse después, para que el
	// nombre de la empresa y el motivo registrado al crear sigan siendo visibles para los operadores.
	if _, err := tx.Exec(`
UPDATE assets
SET task_ids=CASE
    WHEN $1=ANY(task_ids) THEN task_ids
    ELSE array_append(task_ids, $1)
END
WHERE company_id=ANY($2::bigint[])`, taskID, companyIDs); err != nil {
		return err
	}
	if _, err := tx.Exec(`
INSERT INTO task_asset_links(task_id, asset_id, source, source_summary)
SELECT $1, asset.id, $3, 'Empresa vinculada al crear la tarea: ' || company.name
FROM assets asset
JOIN companies company ON company.id=asset.company_id
WHERE asset.company_id=ANY($2::bigint[])
  AND $1=ANY(asset.task_ids)
ON CONFLICT (task_id, asset_id) DO UPDATE
SET source=EXCLUDED.source,
    source_summary=EXCLUDED.source_summary,
    source_node_id=NULL`, taskID, companyIDs, taskCompanyAssetSource); err != nil {
		return err
	}
	return nil
}

func insertTaskRelations(tx *sql.Tx, taskID int64, sourceIDs []int64) error {
	seen := map[int64]bool{}
	for _, sourceID := range sourceIDs {
		if sourceID <= 0 || sourceID == taskID || seen[sourceID] {
			return fmt.Errorf("invalid or duplicate source task id %d", sourceID)
		}
		seen[sourceID] = true
		res, err := tx.Exec(`INSERT INTO task_relations(task_id, source_task_id)
SELECT $1, id FROM tasks WHERE id=$2 AND deleted_at IS NULL`, taskID, sourceID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("source task %d not found", sourceID)
		}
	}
	return nil
}

func insertTaskLLMProfiles(tx *sql.Tx, taskID int64, profileIDs []int64) error {
	seen := map[int64]bool{}
	for position, profileID := range profileIDs {
		if profileID <= 0 || seen[profileID] {
			return fmt.Errorf("invalid or duplicate LLM profile id %d", profileID)
		}
		seen[profileID] = true
		if _, err := tx.Exec(`INSERT INTO task_llm_profiles(task_id, profile_id, position) VALUES ($1,$2,$3)`, taskID, profileID, position); err != nil {
			return err
		}
	}
	return nil
}

const taskCols = `id, COALESCE(name,''), category_id,
COALESCE((SELECT category.name FROM task_categories category WHERE category.id=tasks.category_id),''),
description, goal, exploration_id, status, paused, queued, queued_at, COALESCE(queue_mode,''), llm_profile_id, active_llm_profile_id, COALESCE(parent_ref,''), pinned_at, created_at, completed_at, COALESCE(timeout_seconds,0), COALESCE(plan_heartbeat_seconds,300), COALESCE(coverage_enabled,true), first_run_at, deadline_at`

func scanTask(sc interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	if err := sc.Scan(&t.ID, &t.Name, &t.CategoryID, &t.CategoryName, &t.Description, &t.Goal, &t.ExplorationID, &t.Status, &t.Paused, &t.Queued, &t.QueuedAt, &t.QueueMode, &t.LLMProfileID, &t.ActiveLLMProfileID, &t.ParentRef, &t.PinnedAt, &t.CreatedAt, &t.CompletedAt, &t.TimeoutSeconds, &t.PlanHeartbeatSeconds, &t.CoverageEnabled, &t.FirstRunAt, &t.DeadlineAt); err != nil {
		return nil, err
	}
	t.Pinned = t.PinnedAt != nil
	return &t, nil
}

// SetParentRef registra el id de la tarea padre de una tarea (asociación con
// spawn_task del agente de orquestación).
func (d *DB) SetParentRef(id int64, parentRef string) error {
	_, err := d.Exec(`UPDATE tasks SET parent_ref=NULLIF($2,'') WHERE id=$1`, id, parentRef)
	return err
}

// ListTasks devuelve las tareas vivas, primero las fijadas y luego por id más reciente.
func (d *DB) ListTasks() ([]*Task, error) {
	// id es BIGSERIAL, así que las tareas creadas en el mismo instante también tienen un orden estable y único.
	rows, err := d.Query(`SELECT ` + taskCols + ` FROM tasks WHERE deleted_at IS NULL
ORDER BY (pinned_at IS NOT NULL) DESC, pinned_at DESC NULLS LAST, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := d.hydrateTasksContext(out); err != nil {
		return nil, err
	}
	return out, nil
}

// TaskPatch actualiza los metadatos de la lista de tareas sin cambiar el estado de ejecución.
type TaskPatch struct {
	Name   *string
	Pinned *bool
}

// UpdateTask aplica un cambio parcial de nombre/fijado de la tarea y devuelve la fila actualizada.
// Volver a fijar una tarea ya fijada conserva su posición original.
func (d *DB) UpdateTask(id int64, patch TaskPatch) (*Task, error) {
	task, err := scanTask(d.QueryRow(`UPDATE tasks SET
	name = CASE WHEN $2::boolean THEN $3 ELSE name END,
	pinned_at = CASE
		WHEN $4::boolean IS NULL THEN pinned_at
		WHEN $4::boolean THEN COALESCE(pinned_at, now())
		ELSE NULL
	END
WHERE id=$1 AND deleted_at IS NULL
RETURNING `+taskCols, id, patch.Name != nil, patch.Name, patch.Pinned))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return task, nil
}

// GetTask devuelve una tarea viva (nil si no se encuentra o está eliminada).
func (d *DB) GetTask(id int64) (*Task, error) {
	t, err := scanTask(d.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id=$1 AND deleted_at IS NULL`, id))
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	if err := d.hydrateTaskContext(t); err != nil {
		return nil, err
	}
	return t, nil
}

// SetPaused persiste el indicador de pausa de una tarea.
func (d *DB) SetPaused(id int64, paused bool) error {
	_, err := d.Exec(`UPDATE tasks SET paused=$1 WHERE id=$2`, paused, id)
	return err
}

// Enqueue coloca una tarea al final de la cola de admisión persistente. Repetir
// la operación cuando ya está en cola conserva su posición FIFO original.
func (d *DB) Enqueue(id int64, mode string) error {
	if mode != "bootstrap" && mode != "resume" {
		return fmt.Errorf("invalid queue mode %q", mode)
	}
	_, err := d.Exec(`UPDATE tasks
SET queued=true,
    queued_at=CASE WHEN queued THEN COALESCE(queued_at, now()) ELSE now() END,
    queue_mode=CASE
        WHEN queue_mode='bootstrap' OR $2='bootstrap' THEN 'bootstrap'
        ELSE 'resume'
    END
WHERE id=$1`, id, mode)
	return err
}

// Dequeue quita la retención por concurrencia. clearMode es false cuando un usuario pausa una
// tarea en cola, y así se conserva si su próxima admisión debe inicializarse o reanudarse.
func (d *DB) Dequeue(id int64, clearMode bool) error {
	_, err := d.Exec(`UPDATE tasks
SET queued=false,
    queued_at=NULL,
    queue_mode=CASE WHEN $2 THEN '' ELSE queue_mode END
WHERE id=$1`, id, clearMode)
	return err
}

// SetQueued es la función auxiliar de compatibilidad que usan llamadores antiguos y pruebas. El código
// nuevo de planificación debe usar Enqueue/Dequeue para que los metadatos FIFO sean explícitos.
func (d *DB) SetQueued(id int64, queued bool) error {
	if queued {
		return d.Enqueue(id, "bootstrap")
	}
	return d.Dequeue(id, true)
}

// SetStatus actualiza el estado del ciclo de vida de una tarea. Entrar en un estado terminal
// (done/failed/timeout) registra completed_at una sola vez (COALESCE mantiene estable la primera
// marca); volver a un estado no terminal lo borra, para que una nueva ejecución no tenga una
// hora de finalización obsoleta.
func (d *DB) SetStatus(id int64, status string) error {
	_, err := d.Exec(`
UPDATE tasks
   SET status = $1,
       completed_at = CASE WHEN $1 IN ('done','failed','timeout') THEN COALESCE(completed_at, now()) ELSE NULL END
 WHERE id = $2`, status, id)
	return err
}

// SetTerminalStatusGuarded define un estado terminal solo cuando la tarea NO está ya en uno
// terminal, de modo que una condición de carrera completed↔timeout la gana el primero que escribe (won=true).
// Devuelve won=false (sin error) cuando otro estado terminal ya quedó fijado; quien
// llama lo deja entonces como está. Las transiciones no terminales / nuevas ejecuciones siguen
// usando SetStatus.
func (d *DB) SetTerminalStatusGuarded(id int64, status string) (won bool, err error) {
	res, err := d.Exec(`
UPDATE tasks
   SET status = $1,
       completed_at = COALESCE(completed_at, now())
 WHERE id = $2 AND status NOT IN ('done','failed','timeout')`, status, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// StampFirstRun registra el momento de la primera ejecución real de una tarea y calcula su límite
// absoluto (= ahora + timeoutSeconds). Idempotente: solo registra cuando first_run_at
// sigue en NULL, así los reinicios / reingresos conservan el reloj original. timeoutSeconds<=0
// deja deadline_at en NULL (sin límite de tiempo). Devuelve el límite resultante
// (nil = sin límite/sin cambios).
func (d *DB) StampFirstRun(id int64, timeoutSeconds int) (*time.Time, error) {
	var deadline *time.Time
	err := d.QueryRow(`
UPDATE tasks
   SET first_run_at = COALESCE(first_run_at, now()),
       deadline_at  = CASE
           WHEN first_run_at IS NOT NULL THEN deadline_at            -- ya registrado: no se toca
           WHEN $2 > 0 THEN now() + make_interval(secs => $2)
           ELSE NULL END
 WHERE id = $1
 RETURNING deadline_at`, id, timeoutSeconds).Scan(&deadline)
	return deadline, err
}

// DeleteTask conserva el comportamiento histórico: elimina la tarea y su
// subgrafo de exploración, y conserva los activos globales.
func (d *DB) DeleteTask(id int64) error {
	_, err := d.DeleteTaskCascade(id, false, false)
	return err
}

// DeleteTaskCascade hace un borrado físico de una tarea y su subgrafo de exploración
// (nodos/aristas/actividad vía ON DELETE CASCADE). Opcionalmente, los hallazgos independientes y
// los activos que solo pertenecen a esta tarea se eliminan en la misma transacción; los activos
// compartidos se conservan y solo se les desvincula el id de esta tarea. deleteLLMRecords es
// opcional para no afectar a quienes llaman a la API original de dos opciones.
func (d *DB) DeleteTaskCascade(id int64, deleteAssets, deleteFindings bool, deleteLLMRecords ...bool) (TaskDeleteResult, error) {
	deleteRecords := len(deleteLLMRecords) > 0 && deleteLLMRecords[0]
	return d.DeleteTaskCascadePrepared(id, deleteAssets, deleteFindings, deleteRecords, nil)
}

// DeleteTaskCascadePrepared coordina un borrado externo reversible con la
// cascada de PostgreSQL. Cuando prepare no es nil, la propiedad de los hosts se resuelve y
// prepare se invoca dentro de esta transacción, mientras se excluye a quienes escriben activos y
// anclajes. Los bloqueos se mantienen hasta el commit, lo que cierra la ventana en la que un
// host podría pasar a ser compartido después de que su tráfico ya se hubiera preparado para borrar.
//
// prepare solo debe preparar trabajo reversible. Cualquier error devuelto o un error posterior de
// la base de datos revierte PostgreSQL; quien llama sigue siendo responsable de revertir el
// trabajo externo que su callback haya preparado con éxito.
func (d *DB) DeleteTaskCascadePrepared(
	id int64,
	deleteAssets, deleteFindings, deleteLLMRecords bool,
	prepare func(TaskDeletePreparation) error,
) (TaskDeleteResult, error) {
	var result TaskDeleteResult
	tx, err := d.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var expID int64
	if err := tx.QueryRow(`SELECT exploration_id FROM tasks WHERE id=$1 FOR UPDATE`, id).Scan(&expID); err != nil {
		if err == sql.ErrNoRows {
			return result, nil // ya no existe
		}
		return result, err
	}

	// SHARE ROW EXCLUSIVE entra en conflicto con todo INSERT/UPDATE/DELETE sobre estas
	// tablas y con otro borrado coordinado. Tomar ambos en un orden fijo
	// evita filas fantasma (una fila de activo distinta para el mismo host) y también nuevas
	// referencias de propiedad/anclaje hasta que la transacción de borrado se confirma.
	if deleteAssets || prepare != nil {
		if _, err := tx.Exec(`LOCK TABLE assets, exploration_anchors IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return result, err
		}
	}
	if prepare != nil {
		hosts, err := hostsForTaskDeletion(tx, id, expID)
		if err != nil {
			return result, err
		}
		if err := prepare(TaskDeletePreparation{
			ExplorationID: expID,
			TrafficHosts:  hosts,
		}); err != nil {
			return result, err
		}
	}
	if deleteAssets {
		// La propiedad es la unión de los task_ids explícitos y los anclajes de esta exploración.
		// Un activo solo se puede eliminar cuando ninguna otra tarea viva lo referencia por
		// cualquiera de los dos mecanismos. Esto cubre los activos iniciales antiguos que solo tienen anclaje
		// sin destruir evidencia anclada por otra tarea.
		res, err := tx.Exec(`
WITH candidate_assets AS (
  SELECT id FROM assets WHERE $1 = ANY(task_ids)
  UNION
  SELECT ea.asset_id
  FROM exploration_anchors ea
  JOIN exploration_nodes n ON n.id=ea.node_id
  WHERE n.exploration_id=$2
),
deletable AS (
  SELECT a.id
  FROM assets a
  JOIN candidate_assets c ON c.id=a.id
  WHERE NOT EXISTS (
    SELECT 1 FROM tasks t
    WHERE t.id<>$1 AND t.deleted_at IS NULL AND t.id=ANY(a.task_ids)
  ) AND NOT EXISTS (
    SELECT 1
    FROM exploration_anchors ea
    JOIN exploration_nodes n ON n.id=ea.node_id
    JOIN tasks t ON t.exploration_id=n.exploration_id
    WHERE ea.asset_id=a.id AND t.id<>$1 AND t.deleted_at IS NULL
  )
)
DELETE FROM assets a USING deletable d WHERE a.id=d.id`, id, expID)
		if err != nil {
			return result, err
		}
		result.AssetsDeleted, _ = res.RowsAffected()

		res, err = tx.Exec(`UPDATE assets SET task_ids = array_remove(task_ids, $1) WHERE $1 = ANY(task_ids)`, id)
		if err != nil {
			return result, err
		}
		result.AssetsDetached, _ = res.RowsAffected()
	}
	if deleteFindings {
		res, err := tx.Exec(`DELETE FROM findings WHERE task_id = $1`, id)
		if err != nil {
			return result, err
		}
		result.FindingsDeleted, _ = res.RowsAffected()
	}
	if deleteLLMRecords {
		res, err := tx.Exec(`DELETE FROM llm_records WHERE COALESCE(task_id,'')=$1`, strconv.FormatInt(id, 10))
		if err != nil {
			return result, err
		}
		result.LLMRecordsDeleted, _ = res.RowsAffected()
	}
	// llm_usage (el registro de medición de tokens) intencionalmente NO se elimina con la
	// tarea: se conserva como contabilidad histórica incluso después de que la tarea desaparece.
	if _, err := tx.Exec(`DELETE FROM tasks WHERE id=$1`, id); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM explorations WHERE id=$1`, expID); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
