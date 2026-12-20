package postgres

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/internal/source"
)

type statisticsPlan struct {
	prefix, from, extra string
	args                []any
	deps                dependencies
}

// Resolve optional relationships after fact visibility and before directory filters.
func (r countReader) statisticsPlan(q source.AggregateQuery, metric string) (statisticsPlan, error) {
	p, err := r.factPlan(q, metric)
	if err != nil || !q.Reassign() {
		return p, err
	}
	if err := p.assign(r, q); err != nil {
		return p, err
	}
	if metric == "details" {
		p.extra = fmt.Sprintf(assignmentEvidence, quote(r.module), quote(r.endpoint))
	}
	return p, nil
}

// Fact predicates, including any trend slice, run before target directory filters.
func (r countReader) factPlan(q source.AggregateQuery, metric string) (statisticsPlan, error) {
	var p statisticsPlan
	filters := q.Filters
	if q.Reassign() {
		if (q.AssignmentAtEvent && q.StructureAtUS != nil) || r.assignment == "" || !identifier.MatchString(r.module) || !identifier.MatchString(r.endpoint) || r.module == r.endpoint {
			return p, source.ErrAggregateFilterUnsupported
		}
		filters = maps.Clone(filters)
		delete(filters, "module_id")
		delete(filters, "endpoint_id")
	}
	p.deps = r.dependencies(metric, filters)
	if q.Reassign() {
		p.deps.add("module_id", r.module, metric)
		p.deps.add("endpoint_id", r.endpoint, metric)
	}
	var err error
	p.from, p.args, err = r.scopeSQL(filters)
	return p, err
}

func (p *statisticsPlan) assign(r countReader, q source.AggregateQuery) error {
	p.resolveLinks(r, q, p.from)
	p.from = " FROM assigned WHERE TRUE"
	return p.targetFilters(q.Filters)
}

// Distinct clocks share relation resolution, while every original fact survives
// the join. Fixed queries still resolve only one clock per original identity.
func (p *statisticsPlan) resolveLinks(r countReader, q source.AggregateQuery, where string) {
	module, endpoint, occurred := quote(r.module), quote(r.endpoint), quote(r.occurred)
	var clocks, match, summary string
	if q.AssignmentAtEvent {
		clocks = fmt.Sprintf(eventClocks, module, endpoint, occurred)
		match = " AND a.link_at_us=f." + occurred
		summary = "'assignment_at_event',true"
	} else {
		p.args = append(p.args, *q.StructureAtUS)
		anchor := "$" + strconv.Itoa(4+len(p.args)) + "::bigint"
		clocks = "SELECT *, " + anchor + " AS link_at_us FROM ranked_links"
		summary = "'structure_at_us'," + anchor
	}
	p.prefix = fmt.Sprintf(assignmentSQL, quote(r.schema)+"."+quote(r.assignment), clocks, p.factProjection()+where, module, endpoint, match)
	p.extra = fmt.Sprintf(assignmentTotals, summary)
}

// Keep unrelated columns, including large payloads, out of the shared CTE.
func (p statisticsPlan) factProjection() string {
	seen := make(map[string]bool)
	var columns []string
	for _, d := range p.deps {
		if !seen[d.column] {
			columns = append(columns, quote(d.column))
			seen[d.column] = true
		}
	}
	return "SELECT " + strings.Join(columns, ",")
}

func (p *statisticsPlan) targetFilters(filters map[string]string) error {
	for _, key := range []string{"module_id", "endpoint_id"} {
		if value, ok := filters[key]; ok {
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id <= 0 {
				return source.ErrAggregateFilterUnsupported
			}
			p.args = append(p.args, id)
			p.from += " AND " + quote("@"+key) + "=$" + strconv.Itoa(4+len(p.args))
		}
	}
	return nil
}

const eventClocks = `
 SELECT * FROM ranked_links
 JOIN (SELECT DISTINCT %s AS original_module_id, %s AS original_endpoint_id,
                       %s AS link_at_us FROM scoped_facts) clocks
 USING (original_module_id,original_endpoint_id)`

// The registered view is scoped by project and one relationship role.
// Exact replay collapses only relationship rows. Rank before testing validity
// so a later retraction or correction cannot resurrect an earlier revision.
// Reduce to one row per original identity and clock before joining facts.
const assignmentSQL = `
WITH visible_links AS (
 SELECT DISTINCT original_module_id,original_endpoint_id,link_id,revision,available_at_us,
        valid_from_us,valid_to_us,retracted,module_id,endpoint_id,evidence_ref
 FROM %[1]s WHERE project_id=$1 AND available_at_us<=$4
), ranked_links AS (
 SELECT *, dense_rank() OVER (
   PARTITION BY original_module_id,original_endpoint_id,link_id ORDER BY revision DESC
 ) AS priority,
 count(*) OVER (PARTITION BY original_module_id,original_endpoint_id,link_id,revision) AS copies
 FROM visible_links
), scoped_facts AS (
 %[3]s
), clocked_links AS (
 %[2]s
), active_links AS (
 SELECT *, copies>1 OR link_id IS NULL OR link_id='' OR revision IS NULL OR revision<1
    OR retracted IS NULL OR valid_from_us IS NULL OR (valid_to_us IS NOT NULL AND valid_to_us<=valid_from_us)
    OR module_id IS NULL OR endpoint_id IS NULL OR module_id<1 OR endpoint_id<1
    OR evidence_ref IS NULL OR evidence_ref='' AS invalid
 FROM clocked_links
 WHERE copies>1 OR (priority=1 AND (retracted IS NULL OR (NOT retracted AND
   (valid_from_us IS NULL OR valid_to_us<=valid_from_us OR
   (valid_from_us<=link_at_us AND (valid_to_us IS NULL OR link_at_us<valid_to_us))))))
), resolved_links AS (
 SELECT original_module_id,original_endpoint_id,link_at_us,
   count(*)=1 AND NOT bool_or(invalid) AS unique_link,
   min(module_id) AS target_module,min(endpoint_id) AS target_endpoint,
   min(evidence_ref) AS evidence,min(revision) AS rev,min(available_at_us) AS available
 FROM active_links GROUP BY original_module_id,original_endpoint_id,link_at_us
), assigned AS (
 SELECT f.*,
   CASE WHEN a.unique_link THEN 'matched' WHEN a.unique_link IS NULL THEN 'missing' ELSE 'conflict' END AS "@status",
   CASE WHEN a.unique_link THEN a.target_module END AS "@module_id",
   CASE WHEN a.unique_link THEN a.target_endpoint END AS "@endpoint_id",
   CASE WHEN a.unique_link THEN a.evidence END AS "@evidence",
   CASE WHEN a.unique_link THEN a.rev END AS "@revision",
   CASE WHEN a.unique_link THEN a.available END AS "@available"
 FROM scoped_facts AS f LEFT JOIN resolved_links a
 ON f.%[4]s=a.original_module_id AND f.%[5]s=a.original_endpoint_id%[6]s
) `

const assignmentTotals = ` || jsonb_build_object('assignment',
 (SELECT jsonb_build_object(%s,
  'missing',count(*) FILTER (WHERE "@status"='missing'),
  'conflicts',count(*) FILTER (WHERE "@status"='conflict')) FROM assigned))`

const assignmentEvidence = `,jsonb_build_object(
 'status',"@status",'original_module_id',%s::text,'original_endpoint_id',%s::text,
 'module_id',"@module_id"::text,'endpoint_id',"@endpoint_id"::text,
 'evidence_ref',"@evidence",'revision',"@revision",'available_at_us',"@available")`
