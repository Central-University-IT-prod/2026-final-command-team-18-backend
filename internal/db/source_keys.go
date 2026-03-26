package db

import (
	"context"
	"encoding/json"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func SourceKeysJSONBExpr(sourceKeys []string) (clause.Expr, error) {
	payload, err := json.Marshal(NormalizeSourceKeys(sourceKeys))
	if err != nil {
		return clause.Expr{}, err
	}

	return gorm.Expr("?::jsonb", string(payload)), nil
}

func UpdateBrandSourceKeys(ctx context.Context, dbConn *gorm.DB, brandID uint, sourceKeys []string) error {
	value, err := SourceKeysJSONBExpr(sourceKeys)
	if err != nil {
		return err
	}

	return dbConn.WithContext(ctx).
		Model(&Brand{}).
		Where("id = ?", brandID).
		Update("source_keys", value).Error
}
