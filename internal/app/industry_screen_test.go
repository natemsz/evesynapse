package app

import (
	"context"
	"math"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func TestIndustryScreenEconomics(t *testing.T) {
	ctx := context.Background()
	_, conn, q := buildCorpTestApp(t, nil)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, 999910, "Owner")
	for _, stmt := range []string{
		`INSERT INTO sde_types(type_id,name) VALUES (900001,'Blueprint'),(900002,'Widget'),(900003,'Raw'),(900004,'Fixed'),(900005,'Formula'),(900006,'Intermediate'),(900007,'Formula II'),(900008,'Final')`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,manufacturing_time_seconds,is_reaction) VALUES (900001,900002,3600,false),(900005,900006,3600,true),(900007,900008,3600,true)`,
		`INSERT INTO sde_blueprint_materials VALUES (900001,900003,10),(900001,900004,1),(900005,900003,10),(900007,900006,2)`,
		`INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES(900003,5,999999),(900004,10,999999),(900006,100,999999)`,
		`INSERT INTO market_item_prices(region_id,type_id,buy,sell,mark,raw_best_buy,raw_best_sell,h_sell,h_buy,h_mid,flow_alpha,sell_trust,buy_trust,sell_near_orders,buy_near_orders,daily_volume_14d,confidence,source)
 SELECT 10000002,id,0,0,price,0,0,0,0,0,0,0,0,0,0,100,'high','market' FROM (VALUES(900003,10),(900004,30),(900002,250),(900006,150),(900008,500)) AS prices(id,price)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO blueprint_buildable(user_id,character_id,item_id,blueprint_type,me,te,blueprint_quantity,runs_left,has_skills,has_materials,any_skills,any_materials,computed_at) VALUES ($1,999910,10,900001,0,0,-2,4,true,true,true,true,now()),($1,999910,11,900001,10,20,-1,-1,true,true,true,true,now())`, user.ID); err != nil {
		t.Fatal(err)
	}
	a := db.ScreenIndustryParams{Hub: 10000002, Me: 5, Te: 10, MatFactor: 1, TimeFactor: 1, JobFee: 0.04, SellFee: 0.02, MaxRows: 40, Term: "Widget"}
	price := func() {
		if err := q.ClearSlotDays(ctx, a.Hub); err != nil {
			t.Fatal(err)
		}
		if err := q.PriceSlotDays(ctx, db.PriceSlotDaysParams{Hub: a.Hub, Stamp: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(n int) []db.ScreenIndustryRow {
		t.Helper()
		rows, err := q.ScreenIndustry(ctx, a)
		if err != nil || len(rows) != n {
			t.Fatalf("want %d rows, got %v (%v)", n, rows, err)
		}
		return rows
	}
	execSQL := func(stmt string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	// On a market with no real book none of the four order fields should
	// override Mark, even when a stale quote is still positive.
	execSQL("UPDATE market_item_prices SET no_market=true, ask=1, ask_best=999999, bid=1, bid_best=8888 WHERE type_id BETWEEN 900002 AND 900008")
	price()
	a.BuyOrder = true
	a.Sale = "bid"
	if r := check(1)[0]; r.RGross != 250 || r.RMaterials != 125 {
		t.Fatal(r)
	}
	a.BuyOrder = false
	a.Sale = "ask"
	if r := check(1)[0]; r.RGross != 250 || r.RMaterials != 125 {
		t.Fatal(r)
	}
	// A market group alone cannot qualify a faction or LP blueprint.
	execSQL("UPDATE sde_types SET market_group_id=7 WHERE type_id=900001")
	execSQL("INSERT INTO sde_meta_types (type_id,meta_group_id) VALUES (900002,4)")
	a.Sourcing = "standard"
	price()
	check(0)
	execSQL("UPDATE sde_meta_types SET meta_group_id=1 WHERE type_id=900002")
	execSQL("INSERT INTO lp_offers (corporation_id,offer_id,type_id,lp_cost) VALUES (1,1,900001,250)")
	price()
	check(0)
	a.Sourcing = "lp"
	check(1)
	execSQL("DELETE FROM lp_offers WHERE type_id=900001")
	a.Sourcing = "standard"
	price()
	if check(1)[0].RLiquid {
		t.Fatal("older volume alone counted as recent trade")
	}
	a.Picks = true
	check(0)
	execSQL("UPDATE industry_slot_days SET traded=1000,sale_ask=sale_mark*1.5 WHERE type_id=900002")
	a.Sale = "ask"
	check(0)
	a.Sale = "mark"
	check(1)
	a.Sale = "ask"
	execSQL("UPDATE industry_slot_days SET sale_ask=sale_mark WHERE type_id=900002")
	check(1)
	a.Picks = false
	r := check(1)[0]
	if !r.RKnown || !r.RLiquid || r.RMaterials != 125 || r.RDuration != 3240 || math.Abs(r.RProfit-117.6) > 1e-6 {
		t.Fatalf("fixed material, EIV or fees: %+v", r)
	}
	a.Owned = true
	a.Account = user.ID
	owned := check(2)
	if owned[0].RItem != 11 || owned[0].RMaterials != 120 || owned[0].RDuration != 2880 || owned[1].RMaterials != 130 || owned[1].RDuration != 3600 {
		t.Fatal(owned)
	}
	if owned[0].RCopyRuns != -1 || owned[1].RCopyRuns != 4 || owned[1].RDailyRuns != 4 || math.Abs(owned[1].RPerDay-4*owned[1].RProfit) > 1e-6 {
		t.Fatal(owned)
	}
	// MaxVolPct caps rows by share of daily volume (original makes 30/100 = 30%; 4-run copy makes 4/100 = 4%).
	a.MaxVolPct = 10
	capped := check(1)
	if capped[0].RItem != 10 {
		t.Fatalf("max_vol_pct=10 should keep only 4%% copy, got %+v", capped)
	}
	a.MaxVolPct = 0
	// SortAsc flips column ordering (item 11 has lower materials 120 vs item 10's 130).
	a.Ranking = "inputs"
	a.SortAsc = true
	if asc := check(2); asc[0].RItem != 11 || asc[1].RItem != 10 {
		t.Fatalf("inputs asc: got %+v", asc)
	}
	a.SortAsc = false
	if desc := check(2); desc[0].RItem != 10 || desc[1].RItem != 11 {
		t.Fatalf("inputs desc: got %+v", desc)
	}
	a.Ranking = ""
	a.Pinned = true
	check(0)
	if _, err := conn.ExecContext(ctx, "INSERT INTO blueprint_pins(user_id,blueprint_type_id,pinned_at) VALUES($1,900001,now())", user.ID); err != nil {
		t.Fatal(err)
	}
	check(2)
	a.Account++
	check(0)
	a.Pinned = false
	a.Sourcing = ""
	a.Owned = false
	a.Reactions = true
	a.Me, a.Te = 0, 0
	a.Term = "Final"
	r = check(1)[0]
	if !r.RChainKnown || math.Abs(r.RChainDay-(490-200-12)*8) > 1e-6 {
		t.Fatal(r)
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM market_item_prices WHERE type_id=900003"); err != nil {
		t.Fatal(err)
	}
	if !check(1)[0].RChainKnown {
		t.Fatal("screen changed between sweeps")
	}
	price()
	if check(1)[0].RChainKnown {
		t.Fatal("missing raw price filled from guide")
	}
	a.Reactions = false
	a.Term = "Widget"
	if check(1)[0].RKnown {
		t.Fatal("missing input priced")
	}
	a.Picks = true
	check(0)
}
