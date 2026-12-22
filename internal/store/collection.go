package store

import (
	"context"
	"time"
)

// CollectionGame groups only the player's recorded rows, never another
// account's history. A title can have several regional identifiers.
type CollectionGame struct {
	Name     string           `json:"name"`
	Network  string           `json:"network"`
	TitleIDs []string         `json:"title_ids"`
	Items    []CollectionItem `json:"items"`
}
type CollectionItem struct {
	Name        string     `json:"name,omitempty"`
	Description string     `json:"description,omitempty"`
	Grade       string     `json:"grade,omitempty"`
	Progress    int        `json:"progress"`
	Unlocked    *time.Time `json:"unlocked_at,omitempty"`
}

func (s *Store) Collection(ctx context.Context, account string) ([]CollectionGame, error) {
	rows, err := s.DB.Query(ctx, `SELECT u.title_key, u.network, t.name,
   CASE WHEN c.hidden AND u.unlocked_at IS NULL THEN '' ELSE COALESCE(c.name,'') END,
   CASE WHEN c.hidden AND u.unlocked_at IS NULL THEN '' ELSE COALESCE(c.description,'') END,
   COALESCE(NULLIF(c.grade,''),u.grade),u.progress,u.unlocked_at,
   ARRAY(SELECT native_id FROM title_keys k WHERE k.title_key=u.title_key AND (k.network=u.network OR t.cross_network) ORDER BY native_id)
 FROM unlock u JOIN titles t ON t.key=u.title_key
 LEFT JOIN catalogue c ON c.title_key=u.title_key AND c.achievement_id=u.achievement_id
 WHERE u.account=$1 ORDER BY u.title_key,u.network,u.unlocked_at DESC NULLS LAST,u.progress DESC,u.achievement_id`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []CollectionGame{}
	var prev string
	for rows.Next() {
		var key string
		var game CollectionGame
		var item CollectionItem
		if err := rows.Scan(&key, &game.Network, &game.Name, &item.Name, &item.Description, &item.Grade, &item.Progress, &item.Unlocked, &game.TitleIDs); err != nil {
			return nil, err
		}
		if len(games) == 0 || key != prev || games[len(games)-1].Network != game.Network {
			for _, id := range game.TitleIDs {
				if game.Name == id {
					game.Name = ""
				}
			}
			games = append(games, game)
			prev = key
		}
		last := &games[len(games)-1]
		last.Items = append(last.Items, item)
	}
	return games, rows.Err()
}
