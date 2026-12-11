package db

import "fmt"

// DiscardOpenIntent compensa la creación de un seguimiento cuando falla la admisión de la tarea.
// Quien llama debe seguir teniendo el control de acceso a la ejecución de la tarea, para que la
// intención no pueda tomarse entre esta comprobación y la eliminación. Las aristas y anclas se
// borran en cascada con el nodo; la actividad se elimina explícitamente porque, de lo contrario, su
// FK al nodo pasa a NULL.
func (s *ExplorationStore) DiscardOpenIntent(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM activity WHERE exploration_id=$1 AND node_id=$2`, s.expID, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM exploration_nodes
		WHERE id=$1 AND exploration_id=$2 AND kind='intent' AND state='open'`, id, s.expID)
	if err != nil {
		return err
	}
	removed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if removed != 1 {
		return fmt.Errorf("open intent %d was not available for admission rollback", id)
	}
	return tx.Commit()
}
