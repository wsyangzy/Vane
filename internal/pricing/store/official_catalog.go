package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Versions share the same catalog prefix and use ISO dates, so their lexical
// order also indicates which models were present at the last import.
type CatalogUpgrade struct {
	FirstVersion    string
	ModelVersions   map[string]string
	PreviousRecords []*ModelPricingRecord
}

// A dated catalog is applied once, atomically. User prices and disabled tiers
// stay under user control after this import; restarting cannot recreate them.
func (s *SQLiteModelPricingStore) BackfillOfficialPrices(ctx context.Context, version string, records []*ModelPricingRecord, upgrade *CatalogUpgrade) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pricing_catalog_versions (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		return 0, err
	}
	var applied int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pricing_catalog_versions WHERE version = ?`, version).Scan(&applied); err != nil {
		return 0, err
	}
	if applied > 0 {
		return 0, nil
	}
	st := s.WithTx(tx)
	var lastVersion string
	previousPrices := make(map[[3]string]*ModelPricingRecord)
	if upgrade != nil {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), '') FROM pricing_catalog_versions WHERE version >= ? AND version < ?`, upgrade.FirstVersion, version).Scan(&lastVersion); err != nil {
			return 0, err
		}
		for _, row := range upgrade.PreviousRecords {
			previousPrices[[3]string{row.Provider, row.ModelName, row.ServiceTier}] = row
		}
	}
	changed := 0
	for _, row := range records {
		prior := previousPrices[[3]string{row.Provider, row.ModelName, row.ServiceTier}]
		// An earlier import already supplied these rows. Missing rows and
		// cleared prices are user choices, including across catalog updates.
		alreadyImported := lastVersion != "" && upgrade.ModelVersions[row.ModelName] <= lastVersion
		if alreadyImported && prior == nil {
			continue
		}
		existing, err := st.GetTier(ctx, row.Provider, row.ModelName, row.ServiceTier)
		if err != nil {
			return 0, err
		}
		if existing == nil {
			if alreadyImported {
				continue
			}
			copy := *row
			if _, err := st.Create(ctx, &copy); err != nil {
				return 0, err
			}
			changed++
			continue
		}
		updated := false
		if prior != nil {
			// Replace a published rate only when the entire stored price still
			// matches the previous catalog. A custom price remains unchanged.
			if !refreshUnmodifiedOfficialPrice(existing, prior, row) {
				continue
			}
			updated = true
		} else if lastVersion == "" {
			for _, pair := range []struct {
				target   *float64
				official float64
			}{
				{&existing.CacheWritePrice30m, row.CacheWritePrice30m},
				{&existing.CacheWritePrice12h, row.CacheWritePrice12h},
				{&existing.LongContextCacheWritePrice12h, row.LongContextCacheWritePrice12h},
			} {
				if *pair.target == 0 && pair.official > 0 {
					*pair.target = pair.official
					updated = true
				}
			}
		}
		if updated {
			if err := st.Update(ctx, existing); err != nil {
				return 0, err
			}
			changed++
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pricing_catalog_versions(version) VALUES (?)`, version); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("补齐官方价格失败: %w", err)
	}
	return changed, nil
}

func refreshUnmodifiedOfficialPrice(existing, previous, latest *ModelPricingRecord) bool {
	if existing.LongContextThreshold != previous.LongContextThreshold {
		return false
	}
	prices := []struct {
		target           *float64
		previous, latest float64
	}{
		{&existing.InputPrice, previous.InputPrice, latest.InputPrice},
		{&existing.OutputPrice, previous.OutputPrice, latest.OutputPrice},
		{&existing.CacheReadPrice, previous.CacheReadPrice, latest.CacheReadPrice},
		{&existing.CacheCreationPrice5m, previous.CacheCreationPrice5m, latest.CacheCreationPrice5m},
		{&existing.CacheCreationPrice1h, previous.CacheCreationPrice1h, latest.CacheCreationPrice1h},
		{&existing.CacheWritePrice30m, previous.CacheWritePrice30m, latest.CacheWritePrice30m},
		{&existing.CacheWritePrice12h, previous.CacheWritePrice12h, latest.CacheWritePrice12h},
		{&existing.LongContextInputPrice, previous.LongContextInputPrice, latest.LongContextInputPrice},
		{&existing.LongContextOutputPrice, previous.LongContextOutputPrice, latest.LongContextOutputPrice},
		{&existing.LongContextCacheReadPrice, previous.LongContextCacheReadPrice, latest.LongContextCacheReadPrice},
		{&existing.LongContextCacheWritePrice, previous.LongContextCacheWritePrice, latest.LongContextCacheWritePrice},
		{&existing.LongContextCacheWritePrice12h, previous.LongContextCacheWritePrice12h, latest.LongContextCacheWritePrice12h},
	}
	for _, price := range prices {
		if *price.target != price.previous {
			return false
		}
	}
	existing.LongContextThreshold = latest.LongContextThreshold
	// Refresh the built-in date stamp only if the description is still generated.
	if prefix, _, ok := strings.Cut(latest.Description, " · "); ok {
		if stamp, found := strings.CutPrefix(existing.Description, prefix+" · "); found {
			if _, err := time.Parse(time.DateOnly, stamp); err == nil {
				existing.Description = latest.Description
			}
		}
	}
	for _, price := range prices {
		*price.target = price.latest
	}
	return true
}
