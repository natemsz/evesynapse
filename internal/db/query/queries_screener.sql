-- name: ClearSlotDays :exec
DELETE FROM industry_slot_days WHERE region_id = $1;

-- name: MissingSlotDays :many
SELECT s.region_id, s.swept_at FROM market_region_sweeps s
WHERE s.region_id = ANY(sqlc.arg(hubs)::bigint[])
AND NOT EXISTS (SELECT 1 FROM industry_slot_days d WHERE d.region_id = s.region_id AND d.computed_at >= s.swept_at)
LIMIT 5;

-- name: PriceSlotDays :exec
-- Each line is priced once. Keep unit quantities separate because ME
-- cannot reduce them. A negative coefficient means a missing price.
WITH RECURSIVE recipes AS MATERIALIZED (
    SELECT b.blueprint_type_id AS bp, b.product_type_id AS product,
           b.product_quantity AS qty, b.manufacturing_time_seconds AS secs, b.is_reaction AS rx,
           -- Market categories are not proof of availability. Exclude
           -- known LP offers and special variants even if listed.
           CASE WHEN b.is_reaction THEN 'other'
             WHEN b.blueprint_type_id IN (SELECT type_id FROM lp_offers WHERE lp_cost>0) THEN 'lp'
             WHEN meta.meta_group_id IN (3,4,5,6,15,17,19,52,62,63) THEN 'special'
             WHEN b.blueprint_type_id IN (SELECT product_type_id FROM sde_invention WHERE probability>0) THEN 'invention'
             WHEN form.market_group_id>0 THEN 'market'
             ELSE 'other' END AS access_kind
    FROM sde_blueprints b JOIN sde_types form ON form.type_id=b.blueprint_type_id
    LEFT JOIN sde_meta_types meta ON meta.type_id=b.product_type_id
    WHERE form.published=1 AND b.manufacturing_time_seconds>0 AND b.product_quantity>0
), sub AS (
    SELECT DISTINCT ON (r.product) r.product,r.bp,r.qty
    FROM recipes r WHERE r.rx ORDER BY r.product,r.bp
), lines AS MATERIALIZED (
    SELECT r.bp,m.material_type_id AS mat,m.quantity AS n,
        coalesce(CASE WHEN NOT p.no_market THEN nullif(p.ask,0) END,p.mark,0) AS ask,
        coalesce(CASE WHEN NOT p.no_market THEN nullif(p.bid_best,0) END,p.mark,0) AS bid,
        coalesce(v.volume,0) AS m3, coalesce(g.adjusted_price,-1) AS adjusted,
        sub.bp AS child,sub.qty AS produced
    FROM recipes r JOIN sde_blueprint_materials m ON m.blueprint_type_id=r.bp
    LEFT JOIN sub ON r.rx AND sub.product=m.material_type_id
    LEFT JOIN market_item_prices p ON p.type_id=m.material_type_id AND p.region_id=sqlc.arg(hub)::bigint
        AND p.source NOT IN ('build_cost','fuzzwork') AND (p.source <> 'outside_fallback' OR p.updated_at >= now() - interval '48 hours') AND (p.source <> 'hub_microstructure' OR p.region_id=10000002)
    LEFT JOIN sde_type_physics v ON v.type_id=m.material_type_id
    LEFT JOIN guide_prices g ON g.type_id=m.material_type_id
), nodes(root,bp,degree,runs,path) AS (
    SELECT DISTINCT l.bp,l.bp,0,1::float8,ARRAY[l.bp] FROM lines l WHERE l.child IS NOT NULL
    UNION ALL
    SELECT n.root,l.child,n.degree+(l.n>1)::int,n.runs*l.n/l.produced,n.path||l.child
    FROM nodes n JOIN lines l ON l.bp=n.bp WHERE l.child IS NOT NULL AND NOT l.child=ANY(n.path)
), jobs AS (
    SELECT r.bp AS root,r.bp,-1 AS degree,1::float8 AS runs FROM recipes r
    UNION ALL SELECT n.root,n.bp,n.degree,n.runs FROM nodes n
), parts AS (
    SELECT j.root,j.degree,j.runs,l.mat,l.n,l.ask,l.bid,l.m3,l.adjusted,
           (j.degree=-1 OR l.child IS NULL) AS bought
    FROM jobs j JOIN lines l ON l.bp=j.bp
), totals AS (
    SELECT x.root,x.degree,
      CASE WHEN bool_or(x.bought AND x.ask<=0) THEN -1 ELSE sum(CASE WHEN x.bought AND x.n=1 THEN x.ask*x.runs ELSE 0 END) END AS af,
      sum(CASE WHEN x.bought AND x.n>1 THEN x.ask*x.n*x.runs ELSE 0 END) AS av,
      CASE WHEN bool_or(x.bought AND x.bid<=0) THEN -1 ELSE sum(CASE WHEN x.bought AND x.n=1 THEN x.bid*x.runs ELSE 0 END) END AS bf,
      sum(CASE WHEN x.bought AND x.n>1 THEN x.bid*x.n*x.runs ELSE 0 END) AS bv,
      sum(CASE WHEN x.bought AND x.n=1 THEN x.m3*x.runs ELSE 0 END) AS fm,
      sum(CASE WHEN x.bought AND x.n>1 THEN x.m3*x.n*x.runs ELSE 0 END) AS vm,
      CASE WHEN min(x.adjusted)<0 THEN -1 ELSE sum(x.adjusted*x.n*x.runs) END AS fee,
      array_agg(x.mat) AS inputs
    FROM parts x GROUP BY x.root,x.degree
), durations AS (
    SELECT j.root,j.degree,sum(j.runs*r.secs) AS secs FROM jobs j JOIN recipes r ON r.bp=j.bp GROUP BY j.root,j.degree
)
INSERT INTO industry_slot_days (region_id,blueprint_type_id,power,is_reaction,type_id,product_qty,seconds,
    ask_fixed,ask_variable,bid_fixed,bid_variable,fixed_m3,variable_m3,output_m3,eiv,
    sale_ask,sale_bid,sale_mark,volume,traded,signal,access_kind,inputs,computed_at)
SELECT sqlc.arg(hub)::bigint,t.root,t.degree,r.rx,r.product,r.qty,d.secs,
    t.af,t.av,t.bf,t.bv,t.fm,t.vm,coalesce(v.volume,0)*r.qty,t.fee,
    coalesce(CASE WHEN NOT p.no_market THEN nullif(p.ask_best,0) END,p.mark,0),coalesce(CASE WHEN NOT p.no_market THEN nullif(p.bid,0) END,p.mark,0),coalesce(p.mark,0),
    coalesce(p.daily_volume_14d,0),coalesce(st.isk_traded_7d,0),coalesce(mv.signal,''),r.access_kind,t.inputs,sqlc.arg(stamp)::timestamptz
FROM totals t JOIN recipes r ON r.bp=t.root
JOIN durations d ON d.root=t.root AND d.degree=t.degree
LEFT JOIN market_item_prices p ON p.region_id=sqlc.arg(hub)::bigint AND p.type_id=r.product
    AND p.source NOT IN ('build_cost','fuzzwork') AND (p.source <> 'outside_fallback' OR p.updated_at >= now() - interval '48 hours') AND (p.source <> 'hub_microstructure' OR p.region_id=10000002)
LEFT JOIN sde_type_physics v ON v.type_id=r.product
LEFT JOIN market_region_stats st ON st.region_id=sqlc.arg(hub)::bigint AND st.type_id=r.product
LEFT JOIN market_value_moves mv ON mv.region_id=sqlc.arg(hub)::bigint AND mv.type_id=r.product;

-- name: ScreenIndustry :many
-- Apply reader factors to the stored coefficients. Owned keeps one row
-- per physical blueprint, including copies with different research.
WITH basis AS (
 SELECT d.blueprint_type_id AS bp,d.type_id,d.product_qty,d.seconds,d.volume,d.traded,d.signal,d.access_kind,d.computed_at,
        t.name,coalesce(g.name,'') AS family,coalesce(b.item_id,0)::bigint AS item,
        coalesce(c.name,'') AS pilot,coalesce(b.blueprint_quantity,0) AS original_qty,
        CASE WHEN b.blueprint_quantity=-2 THEN b.runs_left ELSE -1 END AS copy_runs,
        coalesce(b.me,sqlc.arg(me)::bigint) AS actual_me,coalesce(b.te,sqlc.arg(te)::bigint) AS actual_te,
        CASE WHEN sqlc.arg(buy_order)::bool THEN d.bid_fixed ELSE d.ask_fixed END AS fixed,
        CASE WHEN sqlc.arg(buy_order)::bool THEN d.bid_variable ELSE d.ask_variable END AS variable,
        d.fixed_m3,d.variable_m3,d.output_m3,d.eiv,d.sale_mark,
        d.product_qty * CASE sqlc.arg(sale)::text WHEN 'bid' THEN d.sale_bid WHEN 'mark' THEN d.sale_mark ELSE d.sale_ask END AS gross
 FROM industry_slot_days d JOIN sde_types t ON t.type_id=d.type_id
 LEFT JOIN sde_groups g ON g.group_id=t.group_id
 LEFT JOIN blueprint_buildable b ON b.blueprint_type=d.blueprint_type_id AND b.user_id=sqlc.arg(account)::bigint
   AND sqlc.arg(owned)::bool AND b.me IS NOT NULL AND b.te IS NOT NULL
   AND (b.blueprint_quantity=-1 OR b.blueprint_quantity>0 OR (b.blueprint_quantity=-2 AND b.runs_left>0))
 LEFT JOIN characters c ON c.character_id=b.character_id AND c.user_id=sqlc.arg(account)::bigint
 WHERE d.region_id=sqlc.arg(hub)::bigint AND d.power=-1 AND d.is_reaction=sqlc.arg(reactions)::bool
 AND (NOT sqlc.arg(owned)::bool OR c.character_id IS NOT NULL)
 AND (NOT sqlc.arg(pinned)::bool OR (sqlc.arg(owned) AND EXISTS (
      SELECT 1 FROM blueprint_pins pin WHERE pin.user_id=sqlc.arg(account) AND pin.blueprint_type_id=d.blueprint_type_id)))
 AND (sqlc.arg(sourcing)::text='' OR d.access_kind=sqlc.arg(sourcing)
      OR (sqlc.arg(sourcing)='standard' AND d.access_kind IN ('market','invention')))
 AND (sqlc.arg(family)::text='' OR g.name=sqlc.arg(family))
 AND (sqlc.arg(uses)::bigint=0 OR sqlc.arg(uses)=ANY(d.inputs))
 AND d.traded >= sqlc.arg(floor_isk)::float8
 AND (sqlc.arg(term)::text='' OR strpos(lower(t.name),lower(sqlc.arg(term)))>0)
), priced AS (
 SELECT b.*, b.fixed>=0 AND b.eiv>=0 AND b.gross>0 AS known,
   (b.fixed+b.variable*sqlc.arg(mat_factor)::float8*(1-b.actual_me*0.01))*(1+sqlc.arg(buy_fee)::float8) AS materials,
   (b.fixed_m3+b.variable_m3*sqlc.arg(mat_factor)*(1-b.actual_me*0.01)+b.output_m3)*sqlc.arg(haul)::float8 AS freight,
   b.seconds*sqlc.arg(time_factor)::float8*(1-b.actual_te*0.01) AS duration,
   b.eiv*sqlc.arg(job_fee)::float8 AS install,
   b.gross*(1-sqlc.arg(sell_fee)::float8) AS proceeds
 FROM basis b
), capacity AS (
 SELECT p.*,CASE WHEN p.copy_runs>=0 THEN least(p.copy_runs,86400/p.duration)
                 ELSE 86400/p.duration END AS daily_runs
 FROM priced p
), chain AS (
 SELECT k.blueprint_type_id AS bp,
   bool_and(k.eiv>=0 AND CASE WHEN sqlc.arg(buy_order) THEN k.bid_fixed ELSE k.ask_fixed END >=0) AS complete,
   sum(power(sqlc.arg(mat_factor),k.power::float8)*k.seconds)*sqlc.arg(time_factor) AS duration,
   sum(power(sqlc.arg(mat_factor),k.power::float8)*(
      (CASE WHEN sqlc.arg(buy_order) THEN k.bid_fixed+k.bid_variable*sqlc.arg(mat_factor)
          ELSE k.ask_fixed+k.ask_variable*sqlc.arg(mat_factor) END)*(1+sqlc.arg(buy_fee))
      + k.eiv*sqlc.arg(job_fee) + (k.fixed_m3+k.variable_m3*sqlc.arg(mat_factor))*sqlc.arg(haul))) AS cost
 FROM industry_slot_days k WHERE sqlc.arg(reactions) AND k.region_id=sqlc.arg(hub) AND k.power>=0
 GROUP BY k.blueprint_type_id
), scored AS (
 SELECT p.*, p.proceeds-p.materials-p.install-p.freight AS profit,
   (p.traded>0 AND p.volume*7>=p.daily_runs*p.product_qty) AS liquid,
   -- Match pricing.SellOrderWarning at the unit price threshold.
   (sqlc.arg(sale)='ask' AND p.sale_mark>0 AND p.gross>=1.5*p.sale_mark*p.product_qty) AS high_ask,
   coalesce(h.complete AND p.gross>0,false) AS chain_known,
   coalesce((p.proceeds-h.cost-p.output_m3*sqlc.arg(haul))*86400/nullif(h.duration,0),0) AS chain_day
 FROM capacity p LEFT JOIN chain h ON h.bp=p.bp
), ranked AS (
 SELECT s.*, s.profit*s.daily_runs AS per_day,coalesce(s.profit*100/nullif(s.proceeds,0),0) AS margin
 FROM scored s
 WHERE (NOT sqlc.arg(picks)::bool OR (s.known AND s.liquid AND NOT s.high_ask AND s.profit>0))
 AND (sqlc.arg(max_vol_pct)::float8<=0 OR (s.volume>0 AND s.daily_runs*s.product_qty*100<=s.volume*sqlc.arg(max_vol_pct)::float8))
)
SELECT r.bp::bigint,r.type_id::bigint,r.name::text,r.family::text,r.item::bigint,r.pilot::text,
 r.original_qty::bigint,r.copy_runs::bigint,r.daily_runs::float8,r.access_kind::text,r.sale_mark::float8,r.actual_me::bigint,r.actual_te::bigint,r.product_qty::bigint,r.duration::float8,r.volume::float8,
 r.traded::float8,r.signal::text,r.materials::float8,r.install::float8,r.gross::float8,r.known::bool,r.liquid::bool,
 r.profit::float8,r.per_day::float8,r.margin::float8,r.chain_known::bool,r.chain_day::float8,r.computed_at::timestamptz,
 count(*) OVER()::bigint AS matches
FROM ranked r
ORDER BY
 CASE WHEN sqlc.arg(ranking)::text='name' THEN true ELSE r.known END DESC,
 CASE WHEN sqlc.arg(ranking)::text IN ('slotday','margin','profit','chain') THEN r.liquid ELSE true END DESC,
 CASE WHEN sqlc.arg(ranking)::text IN ('slotday','margin','profit','chain') THEN r.high_ask ELSE false END ASC,
 CASE WHEN sqlc.arg(ranking)::text='chain' THEN r.chain_known ELSE true END DESC,
 CASE WHEN sqlc.arg(ranking)::text='name' AND sqlc.arg(sort_asc)::bool THEN r.name END ASC,
 CASE WHEN sqlc.arg(ranking)::text='name' AND NOT sqlc.arg(sort_asc)::bool THEN r.name END DESC,
 CASE WHEN sqlc.arg(ranking)::text<>'name' AND sqlc.arg(sort_asc)::bool THEN
  CASE sqlc.arg(ranking)::text
   WHEN 'inputs' THEN r.materials
   WHEN 'install' THEN r.install
   WHEN 'output' THEN r.gross
   WHEN 'profit' THEN r.profit
   WHEN 'margin' THEN r.margin
   WHEN 'chain' THEN r.chain_day
   WHEN 'demand' THEN r.traded
   ELSE r.per_day
  END
 END ASC,
 CASE WHEN sqlc.arg(ranking)::text<>'name' AND NOT sqlc.arg(sort_asc)::bool THEN
  CASE sqlc.arg(ranking)::text
   WHEN 'inputs' THEN r.materials
   WHEN 'install' THEN r.install
   WHEN 'output' THEN r.gross
   WHEN 'profit' THEN r.profit
   WHEN 'margin' THEN r.margin
   WHEN 'chain' THEN r.chain_day
   WHEN 'demand' THEN r.traded
   ELSE r.per_day
  END
 END DESC,
 r.name,r.bp,r.item
LIMIT sqlc.arg(max_rows)::int OFFSET sqlc.arg(skip_rows)::int;

-- name: LockSlotDaySweep :one
SELECT swept_at FROM market_region_sweeps WHERE region_id=$1 FOR UPDATE;
