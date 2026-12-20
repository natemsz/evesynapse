package app

import (
	"context"
	"fmt"
	"sort"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pricing"
)

func (app *Application) loadRegionBookVolumes(ctx context.Context, regionID int64, nb *hubBook) error {
	// Sold per day per type, the 7-day average the scanner and
	// tradefinder read. History ingest keeps it current on the
	// region's stats rows (RefreshMarketRegionStatAvgVolume), so the
	// sweep reads those; only types the region's book has just
	// gained are computed here, by key. Types with no recorded
	// history store 0.
	avgRows, err := app.queries.ListMarketRegionAvgVolumes(ctx, regionID)
	if err != nil {
		return err
	}
	nb.avgVolume = make(map[int64]float64, len(nb.types))
	for _, row := range avgRows {
		nb.avgVolume[row.TypeID] = row.AvgDailyVolume
	}
	var gained []int64
	for typeID := range nb.types {
		if _, ok := nb.avgVolume[typeID]; !ok {
			gained = append(gained, typeID)
		}
	}
	if len(gained) > 0 && app.historyMemOn() {
		for typeID, v := range app.histMem.avgDailyVolumes(regionID, gained) {
			nb.avgVolume[typeID] = v
		}
	} else if len(gained) > 0 {
		newRows, err := app.queries.ListMarketAvgDailyVolumesForTypes(ctx, db.ListMarketAvgDailyVolumesForTypesParams{RegionID: regionID, TypeIds: gained})
		if err != nil {
			return err
		}
		for _, row := range newRows {
			nb.avgVolume[row.TypeID] = row.AvgDailyVolume
		}
	}
	return nil
}

// preparedRegionBook holds the figures computed before taking the region
// write lock. The transaction still reads stored station bests on a cold start.
type preparedRegionBook struct {
	itemPrices  []pricing.ItemPrice
	statsByType map[int64]regionTypeStats
	bookByType  map[int64][]bookRow
	priceByType map[int64]pricing.ItemPrice
	stations    map[stationKey]*stationAccum
	stationKeys []stationKey
	oldBests    map[stationKey]stationAccum
	leaderAcc   map[int64]*stationLeaderAccum
	leaderKeys  []int64
}

func (app *Application) prepareRegionBook(ctx context.Context, regionID int64, nb, ob *hubBook, res regionStoreResult) (*preparedRegionBook, error) {
	now := nb.sweptAt
	aggregate := isMadeUpMarketRegion(regionID)
	// Load Layer 2 HistoryAnchors (O(1) RAM map in normal mode, single
	// region-scoped SELECT in LOW_RAM_MODE=1).
	regionAnchors, err := app.loadRegionAnchors(ctx, regionID)
	if err != nil {
		return nil, fmt.Errorf("history anchors: %w", err)
	}
	var forgeAnchors map[int64]pricing.HistoryAnchor
	if regionID != defaultMarketRegion && regionID != globalMarketRegion {
		if fa, ferr := app.loadRegionAnchors(ctx, defaultMarketRegion); ferr == nil {
			forgeAnchors = fa
		}
	}

	// The typicals' anchors, read before the write replaces the rows
	// they come from.
	anchors, err := app.typicalAnchors(ctx, regionID, res.changed, now)
	if err != nil {
		return nil, fmt.Errorf("typical anchors: %w", err)
	}
	statsByType := make(map[int64]regionTypeStats, len(res.changed))
	bookByType := make(map[int64][]bookRow, len(res.changed))
	stations := make(map[stationKey]*stationAccum)
	itemPrices := make([]pricing.ItemPrice, 0, len(res.changed))
	priceByType := make(map[int64]pricing.ItemPrice, len(res.changed))
	hub := app.buyWalkTarget(ctx, regionID)
	for _, typeID := range res.changed {
		tb := nb.types[typeID]
		var anchorPtr, hubAnchorPtr *pricing.HistoryAnchor
		if a, ok := regionAnchors[typeID]; ok {
			cp := a
			anchorPtr = &cp
		}
		if fa, ok := forgeAnchors[typeID]; ok {
			cp := fa
			hubAnchorPtr = &cp
		}
		var dailyVol float64
		if anchorPtr != nil {
			dailyVol = anchorPtr.DailyVolume14d
		}
		qBuyTarget := pricing.TargetFillDepth(dailyVol)
		sellsAsc := bookOrdersToPricing(tb, false)
		buysDesc := bookOrdersToPricing(tb, true)
		if ip, ok := pricing.ComputeItemPrice(int32(regionID), int32(typeID), sellsAsc, buysDesc, anchorPtr, hubAnchorPtr, hub, now); ok {
			itemPrices = append(itemPrices, ip)
			priceByType[typeID] = ip
		}
		st, rows := typeFigures(tb, anchors[typeID], qBuyTarget)
		statsByType[typeID] = st
		if aggregate {
			// A made-up region's book is held in memory only: the
			// item page and appraisal read the held book at any age.
			continue
		}
		bookByType[typeID] = rows
		for loc, acc := range typeStations(tb, qBuyTarget) {
			stations[stationKey{LocationID: loc, TypeID: typeID}] = acc
		}
	}
	// History carry-forward for items traded within the history's life
	// (MaxAnchorCarryDays) that currently have no live orders (a buyout, a
	// rare item between listings): their own record of real trades keeps
	// speaking, ahead of any outside aggregate (Nate 2026-12-03).
	carryTypes := res.gone
	if res.full {
		carryTypes = make([]int64, 0)
		for tID := range regionAnchors {
			if nb.types[tID] == nil {
				carryTypes = append(carryTypes, tID)
			}
		}
	}
	for _, tID := range carryTypes {
		if nb.types[tID] != nil {
			continue
		}
		a, ok := regionAnchors[tID]
		if !ok || now.Sub(a.LastHistoryDate) > time.Duration(pricing.MaxAnchorCarryDays*24)*time.Hour {
			continue
		}
		cp := a
		if ip, ok := pricing.ComputeItemPrice(int32(regionID), int32(tID), nil, nil, &cp, nil, pricing.BuyTarget{}, now); ok {
			itemPrices = append(itemPrices, ip)
			priceByType[tID] = ip
		}
	}
	stationKeys := make([]stationKey, 0, len(stations))
	for k := range stations {
		stationKeys = append(stationKeys, k)
	}
	sort.Slice(stationKeys, func(i, j int) bool {
		if stationKeys[i].LocationID != stationKeys[j].LocationID {
			return stationKeys[i].LocationID < stationKeys[j].LocationID
		}
		return stationKeys[i].TypeID < stationKeys[j].TypeID
	})

	leaderAcc, leaderKeys := app.prepareStationLeaderboard(ctx, regionID, nb, priceByType, regionAnchors, forgeAnchors)

	// Station heat (schema 120): the station bests this sweep
	// replaces. From the previous book when one is held, otherwise
	// from the stored rows.
	oldBests := make(map[stationKey]stationAccum)
	if ob != nil && !aggregate {
		for _, typeID := range res.changed {
			if tb := ob.types[typeID]; tb != nil {
				// Only the bests are read: no anchors needed, and the
				// same margin-scam rule as the new bests.
				fill := pricing.TargetFillDepth(regionAnchors[typeID].DailyVolume14d)
				for loc, acc := range typeStations(tb, fill) {
					oldBests[stationKey{LocationID: loc, TypeID: typeID}] = *acc
				}
			}
		}
	}
	return &preparedRegionBook{
		itemPrices:  itemPrices,
		statsByType: statsByType,
		bookByType:  bookByType,
		priceByType: priceByType,
		stations:    stations,
		stationKeys: stationKeys,
		oldBests:    oldBests,
		leaderAcc:   leaderAcc,
		leaderKeys:  leaderKeys,
	}, nil
}

type stationLeaderAccum struct {
	sellOrders, buyOrders int64
	sellValue, buyValue   float64
	tradeWorth            float64
}

// Station leaderboard figures (P5), from the whole book: one row
// per station with the player open-order count and open ISK value
// per side, so the leaderboard page never aggregates at render.
// NPC-seeded orders (duration > 90 days; EVE player orders cap at
// 90 days while NPC BPO and skillbook orders carry 365-day
// durations) are excluded so permanent NPC stock at empire school
// and shipyard stations cannot outrank real trading hubs. Only
// player orders priced inside each item's Low90..High90 band and
// within 5x of the median (plus the item's traded-history anchor,
// or The Forge's stored Mark on thin books with no history) count
// toward open value so outlier listings cannot distort
// rankings.
func (app *Application) prepareStationLeaderboard(ctx context.Context, regionID int64, nb *hubBook, priceByType map[int64]pricing.ItemPrice, regionAnchors, forgeAnchors map[int64]pricing.HistoryAnchor) (map[int64]*stationLeaderAccum, []int64) {
	if isMadeUpMarketRegion(regionID) {
		return nil, nil
	}
	const maxPlayerOrderDuration = 90
	leaderAcc := make(map[int64]*stationLeaderAccum)
	leaderTypes := nb.types
	// Items with no traded history here or in The Forge fall back to The
	// Forge's stored Mark on thin sides (the item's own unanchored Mark is
	// its best price, so a bait order would set its own band).
	var forgeMarks map[int64]float64
	if regionID != defaultMarketRegion && regionID != globalMarketRegion {
		var unanchored []int64
		for typeID := range leaderTypes {
			if regionAnchors[typeID].HMid <= 0 && forgeAnchors[typeID].HMid <= 0 {
				unanchored = append(unanchored, typeID)
			}
		}
		forgeMarks = app.storedForgeMarks(ctx, unanchored)
	}
	for typeID, tb := range leaderTypes {
		// Anchor band from unified Layer 2/3 (identical in normal and
		// LOW_RAM_MODE). Only an anchored Mark counts.
		var refMid float64
		if ip, ok := priceByType[typeID]; ok && ip.Mark > 0 && ip.HMid > 0 {
			refMid = ip.Mark
		} else if a, ok := regionAnchors[typeID]; ok && a.HMid > 0 {
			refMid = a.HMid
		} else if fa, ok := forgeAnchors[typeID]; ok && fa.HMid > 0 {
			refMid = fa.HMid
		}
		// Track per-station filtered depth weight for allocating regional
		// DailyVolume14d * HMid trade worth across stations in this region.
		var itemTradeWorth float64
		if a, ok := regionAnchors[typeID]; ok && a.DailyVolume14d > 0 && a.HMid > 0 {
			itemTradeWorth = a.DailyVolume14d * a.HMid
		}
		var stationDepthShare map[int64]float64
		var totalDepthShare float64
		if itemTradeWorth > 0 {
			stationDepthShare = make(map[int64]float64)
		}

		for _, side := range [][]bookOrder{tb.sells, tb.buys} {
			if len(side) == 0 {
				continue
			}
			playerSide := filterPlayerOrders(side, maxPlayerOrderDuration)
			if len(playerSide) == 0 {
				continue
			}
			low90, high90 := bookSideBand90(playerSide)
			if len(playerSide) >= 3 {
				if med := medianBookPrice(playerSide); med > 0 {
					if low90 < med/5 {
						low90 = med / 5
					}
					if high90 > med*5 {
						high90 = med * 5
					}
				}
			}
			ref := refMid
			if ref <= 0 && len(playerSide) < 10 {
				ref = forgeMarks[typeID]
			}
			if ref > 0 {
				if low90 < ref/5 {
					low90 = ref / 5
				}
				if high90 > ref*5 {
					high90 = ref * 5
				}
			}
			for _, o := range playerSide {
				if o.LocationID <= 0 {
					continue
				}
				acc := leaderAcc[o.LocationID]
				if acc == nil {
					acc = &stationLeaderAccum{}
					leaderAcc[o.LocationID] = acc
				}
				if o.IsBuy {
					acc.buyOrders++
				} else {
					acc.sellOrders++
				}
				inBand := o.Price >= low90 && o.Price <= high90
				if !inBand {
					continue
				}
				val := o.Price * float64(o.VolumeRemain)
				if o.IsBuy {
					acc.buyValue += val
				} else {
					acc.sellValue += val
				}
				if stationDepthShare != nil {
					stationDepthShare[o.LocationID] += val
					totalDepthShare += val
				}
			}
		}
		if itemTradeWorth > 0 && totalDepthShare > 0 {
			for loc, share := range stationDepthShare {
				if acc := leaderAcc[loc]; acc != nil {
					acc.tradeWorth += itemTradeWorth * (share / totalDepthShare)
				}
			}
		}
	}
	leaderKeys := make([]int64, 0, len(leaderAcc))
	for loc := range leaderAcc {
		leaderKeys = append(leaderKeys, loc)
	}
	sort.Slice(leaderKeys, func(i, j int) bool { return leaderKeys[i] < leaderKeys[j] })
	return leaderAcc, leaderKeys
}
