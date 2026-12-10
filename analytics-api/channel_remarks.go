package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

type channelRemark struct {
	SourceID string `json:"source_id"`
	Provider string `json:"provider"`
	Remark   string `json:"remark"`
	Revision int64  `json:"revision"`
}

func (s *Service) channelRemarks(w http.ResponseWriter, r *http.Request) {
	rows, err := s.control.db.QueryContext(r.Context(), `SELECT source_id,provider,remark,revision FROM console_channel_remarks`)
	if err != nil {
		http.Error(w, "渠道备注读取失败，请重试。", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	data := []channelRemark{}
	for rows.Next() {
		var entry channelRemark
		if err := rows.Scan(&entry.SourceID, &entry.Provider, &entry.Remark, &entry.Revision); err != nil {
			http.Error(w, "渠道备注读取失败，请重试。", http.StatusServiceUnavailable)
			return
		}
		data = append(data, entry)
	}
	if rows.Err() != nil {
		http.Error(w, "渠道备注读取失败，请重试。", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (s *Service) saveChannelRemark(w http.ResponseWriter, r *http.Request) {
	var input struct {
		SourceID string  `json:"source_id"`
		Provider string  `json:"provider"`
		Remark   *string `json:"remark"`
		Revision *int64  `json:"revision"`
	}
	if !decodeControl(w, r, &input) {
		return
	}
	if strings.TrimSpace(input.SourceID) == "" || strings.TrimSpace(input.Provider) == "" ||
		len(input.SourceID) > 256 || len(input.Provider) > 1024 ||
		strings.ContainsAny(input.SourceID+input.Provider, "\x00\r\n") || input.Revision == nil || *input.Revision < 0 {
		http.Error(w, "渠道或备注版本无效，请重新打开备注。", http.StatusBadRequest)
		return
	}
	if input.Remark == nil || strings.ContainsRune(*input.Remark, 0) || utf8.RuneCountInString(*input.Remark) > 1000 {
		http.Error(w, "请输入最多 1000 个字符的备注。", http.StatusBadRequest)
		return
	}
	entry := channelRemark{SourceID: input.SourceID, Provider: input.Provider, Remark: *input.Remark}
	query := `UPDATE console_channel_remarks SET remark=$3,revision=revision+1
		WHERE source_id=$1 AND provider=$2 AND revision=$4 RETURNING revision`
	args := []any{entry.SourceID, entry.Provider, entry.Remark, *input.Revision}
	if *input.Revision == 0 {
		query = `INSERT INTO console_channel_remarks(source_id,provider,remark,revision) VALUES($1,$2,$3,1)
			ON CONFLICT(source_id,provider) DO NOTHING RETURNING revision`
		args = args[:3]
	}
	err := s.control.db.QueryRowContext(r.Context(), query, args...).Scan(&entry.Revision)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "备注已变化，请读取最新备注后再保存。", http.StatusConflict)
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		http.Error(w, "渠道来源已移除，请刷新渠道观测。", http.StatusNotFound)
	case err != nil:
		http.Error(w, "未能确认备注保存结果，请读取最新备注。", http.StatusServiceUnavailable)
	default:
		writeJSON(w, http.StatusOK, entry)
	}
}
