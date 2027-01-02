package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

func scanPointers(values []any) []any {
	ptrs := make([]any, len(values))
	for i := range values {
		ptrs[i] = &values[i]
	}
	return ptrs
}

func (t sourceTable) copyTo(src, dst *gorm.DB) error {
	columns := t.DBNames
	var read, write, keyColumns []string
	var keyIndexes []int
	for i, name := range columns {
		field := t.FieldsByDBName[name]
		if field.PrimaryKey {
			keyColumns = append(keyColumns, quote(name))
			keyIndexes = append(keyIndexes, i)
		}
		col := "s." + quote(name)
		// NOTE: SQLite 驱动会把非法时间静默转为零时间，布尔值也可能丢失原值。
		switch field.GORMDataType {
		case schema.Time, schema.Bool:
			col = "CAST(" + col + " AS TEXT)"
		}
		read = append(read, col)
		write = append(write, quote(name))
	}
	if len(keyColumns) == 0 {
		return errors.New("缺少主键，无法核验导入结果")
	}
	order := "s." + strings.Join(keyColumns, ",s.")
	rows, err := src.Raw("SELECT " + strings.Join(read, ",") + " FROM " + quote(t.Table) + " s ORDER BY " + order).Rows()
	if err != nil {
		return errors.New("读取源列失败")
	}
	defer rows.Close()
	insert := "INSERT INTO " + quote(t.Table) + " (" + strings.Join(write, ",") + ") VALUES "
	values := "(" + strings.Repeat("?,", len(columns)-1) + "?)"
	returning := " RETURNING " + strings.Join(keyColumns, ",")
	var count int64
	var params []any
	var batchBytes int
	flush := func() error {
		rowCount := len(params) / len(columns)
		query := insert + strings.Repeat(values+",", rowCount-1) + values + returning
		if err := t.insertBatch(dst, query, params, keyIndexes); err != nil {
			return fmt.Errorf("截至第 %d 行的批次: %w", count, err)
		}
		params = nil
		batchBytes = 0
		return nil
	}
	row := make([]any, len(columns))
	ptrs := scanPointers(row)
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("第 %d 行读取失败", count+1)
		}
		for i, name := range columns {
			v, err := convertValue(row[i], t.FieldsByDBName[name].GORMDataType)
			if err != nil {
				return fmt.Errorf("第 %d 行 %s: %w", count+1, name, err)
			}
			switch data := v.(type) {
			case string:
				batchBytes += len(data)
			case []byte:
				batchBytes += len(data)
			}
			params = append(params, v)
		}
		count++
		// NOTE: 单条转录或模组原件可能有数 MB，按行数和数据体积共同限制每批内存。
		if len(params) >= 100*len(columns) || batchBytes >= 4<<20 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("第 %d 行之后读取失败", count)
	}
	if len(params) > 0 {
		if err := flush(); err != nil {
			return err
		}
	}
	var copied int64
	if err := dst.Table(t.Table).Count(&copied).Error; err != nil {
		return err
	}
	if count != t.count || copied != t.count {
		return fmt.Errorf("行数不符，原库 %d，副本 %d，目标 %d", t.count, count, copied)
	}
	for _, pk := range t.PrimaryFields {
		if !pk.AutoIncrement {
			continue
		}
		if err := t.restartSequence(dst, pk.DBName); err != nil {
			return err
		}
	}
	return nil
}

// NOTE: RETURNING 不保证行序，按完整主键核对。用 JSON 数组保留路径等文本里的分隔符。
func (t sourceTable) insertBatch(db *gorm.DB, query string, params []any, keyIndexes []int) error {
	keys := make(map[string]bool)
	key := make([]any, len(keyIndexes))
	for row := range slices.Chunk(params, len(t.DBNames)) {
		for i, index := range keyIndexes {
			key[i] = row[index]
		}
		encoded, err := json.Marshal(key)
		if err != nil {
			return errors.New("源主键编码失败")
		}
		keys[string(encoded)] = true
	}
	rows, err := db.Raw(query, params...).Rows()
	if err != nil {
		return writeError(err)
	}
	defer rows.Close()
	ptrs := scanPointers(key)
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return errors.New("读取目标主键失败")
		}
		encoded, err := json.Marshal(key)
		if err != nil || !keys[string(encoded)] {
			return errors.New("目标主键不匹配")
		}
		delete(keys, string(encoded))
	}
	if err := rows.Err(); err != nil {
		return writeError(err)
	}
	if len(keys) != 0 {
		return errors.New("目标缺少主键")
	}
	return nil
}

func writeError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("写入失败，SQLSTATE %s，列 %s，约束 %s", pgErr.Code, pgErr.ColumnName, pgErr.ConstraintName)
	}
	return errors.New("写入失败，请检查数据类型和数据库连接")
}

func (t sourceTable) restartSequence(db *gorm.DB, pk string) error {
	var seq string
	var maxID int64
	if err := db.Raw("SELECT pg_get_serial_sequence(?, ?), coalesce(max("+quote(pk)+"), 0) FROM "+quote(t.Table), t.Table, pk).Row().Scan(&seq, &maxID); err != nil {
		return err
	}
	// NOTE: 序列名由 PostgreSQL 返回且已限定 schema；RESTART 随导入事务回滚，setval 不会。
	next := max(t.highWater, maxID, 0) + 1
	return db.Exec(fmt.Sprintf("ALTER SEQUENCE %s RESTART WITH %d", seq, next)).Error
}

func convertValue(value any, kind schema.DataType) (any, error) {
	if value == nil {
		return nil, nil
	}
	if b, ok := value.([]byte); ok && kind != schema.Bytes {
		value = string(b)
	}
	switch kind {
	case schema.Bool:
		switch value {
		case "0", "false":
			return false, nil
		case "1", "true":
			return true, nil
		}
		return nil, errors.New("无效布尔值")
	case schema.Time:
		text := strings.TrimSuffix(value.(string), "Z")
		for _, layout := range sqlite3.SQLiteTimestampFormats {
			if instant, err := time.Parse(layout, text); err == nil {
				return instant, nil
			}
		}
		return nil, errors.New("无效时间")
	}
	return value, nil
}
