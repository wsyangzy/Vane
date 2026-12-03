package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

type legacyProfileTarget struct {
	ProfileID                int64 `json:"profile_id"`
	ChannelID                int64 `json:"channel_id"`
	GroupID                  int64 `json:"group_id"`
	ChatCompletionsNonStream *bool `json:"chat_completions_non_stream"`
}

type legacyProfileRule struct {
	ProfileID int64
	ID        int64
	Targets   string
}

func migrateProfileMemberChatBridge(ctx context.Context, tx *sql.Tx) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('routing_profile_members') WHERE name='chat_completions_non_stream'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE routing_profile_members ADD COLUMN chat_completions_non_stream INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}

	rows, err := tx.QueryContext(ctx, `SELECT profile_id,id,targets_json FROM routing_profile_rules WHERE targets_json LIKE '%chat_completions_non_stream%'`)
	if err != nil {
		return err
	}
	var rules []legacyProfileRule
	for rows.Next() {
		var rule legacyProfileRule
		if err = rows.Scan(&rule.ProfileID, &rule.ID, &rule.Targets); err != nil {
			rows.Close()
			return err
		}
		rules = append(rules, rule)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}

	for _, rule := range rules {
		var targets []legacyProfileTarget
		if err = json.Unmarshal([]byte(rule.Targets), &targets); err != nil {
			return fmt.Errorf("decode legacy routing targets for profile %d rule %d: %w", rule.ProfileID, rule.ID, err)
		}
		var paths []string
		for index, target := range targets {
			if target.ChatCompletionsNonStream == nil {
				continue
			}
			paths = append(paths, fmt.Sprintf("$[%d].chat_completions_non_stream", index))
			if !*target.ChatCompletionsNonStream {
				continue
			}
			if target.ProfileID > 0 {
				if _, err = tx.ExecContext(ctx, `UPDATE routing_profile_members SET chat_completions_non_stream=1 WHERE profile_id=?`, target.ProfileID); err != nil {
					return err
				}
				continue
			}
			if target.ChannelID > 0 {
				if err = enableLegacyTargetChannel(ctx, tx, rule.ProfileID, target.ChannelID, target.GroupID); err != nil {
					return err
				}
			}
		}
		if len(paths) == 0 {
			continue
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(paths)), ",")
		args := make([]any, 0, len(paths)+2)
		for _, path := range paths {
			args = append(args, path)
		}
		args = append(args, rule.ProfileID, rule.ID)
		query := `UPDATE routing_profile_rules SET targets_json=json_remove(targets_json, ` + placeholders + `) WHERE profile_id=? AND id=?`
		if _, err = tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

func enableLegacyTargetChannel(ctx context.Context, tx *sql.Tx, profileID, channelID, groupID int64) error {
	if groupID == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE routing_profile_members SET chat_completions_non_stream=1 WHERE profile_id=? AND channel_id=?`, profileID, channelID); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE routing_profile_members SET chat_completions_non_stream=1 WHERE profile_id=? AND channel_id=? AND (group_id=? OR group_id=0)`, profileID, channelID, groupID); err != nil {
			return err
		}
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM routing_profile_members WHERE profile_id=? AND channel_id=? AND chat_completions_non_stream=1`, profileID, channelID).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	var position int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position),-1)+1 FROM routing_profile_members WHERE profile_id=?`, profileID).Scan(&position); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO routing_profile_members(profile_id,position,channel_id,group_id,weight,enabled,upstream_model,chat_completions_non_stream) VALUES(?,?,?,?,1,0,'',1)`, profileID, position, channelID, groupID)
	return err
}
