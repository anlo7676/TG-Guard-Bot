package store

import (
	"context"
	"time"
)

// BanMessageIDs uses Telegram's send date, not the date of an edit or a
// moderation decision. Only top-level messages belong to the sender. A reply
// may embed another member's message and a channel can have a synthetic From.
func (s *Store) BanMessageIDs(ctx context.Context, chat, user int64, before time.Time) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT m.mid
 FROM update_inbox i
 JOIN JSON_TABLE(JSON_ARRAY(i.payload->'$.message',i.payload->'$.edited_message'), '$[*]' COLUMNS (
   mid BIGINT PATH '$.message_id', chat BIGINT PATH '$.chat.id', author BIGINT PATH '$.from.id',
   sent BIGINT PATH '$.date', sender BIGINT PATH '$.sender_chat.id',
   joined BIGINT PATH '$.new_chat_members[0].id', departed BIGINT PATH '$.left_chat_member.id'
 )) AS m ON m.chat=i.partition_id
 WHERE i.partition_id=? AND i.retention_done=FALSE AND i.created_at<=?
 AND i.created_at>UTC_TIMESTAMP(6)-INTERVAL 48 HOUR
 AND m.author=? AND m.mid>0 AND m.sender IS NULL AND m.joined IS NULL AND m.departed IS NULL
 AND m.sent>UNIX_TIMESTAMP()-172800 ORDER BY m.mid DESC`, chat, before, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) BanOutcome(ctx context.Context, key string) (Punishment, error) {
	var p Punishment
	err := s.DB.QueryRowContext(ctx, `SELECT status,acted,deleted FROM punishments
 WHERE event_key=? AND source='manual' AND decision->>'$.action'='ban'`, key).Scan(&p.Status, &p.Acted, &p.Deleted)
	return p, err
}
