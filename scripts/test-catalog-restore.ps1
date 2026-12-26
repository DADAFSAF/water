# Only invoked on the disposable cluster owned by test-catalog.ps1.
param([Parameter(Mandatory)][int]$Port,[Parameter(Mandatory)][string]$Archive)
$ErrorActionPreference = 'Stop'
$connection = @('-h','127.0.0.1','-p',"$Port",'-U','water_admin')
function Invoke-DrillSql([string]$Database,[string]$Statement) {
    # Windows PowerShell strips embedded JSON quotes in native argv.
    $result = $Statement | psql @connection -X -qAt -v ON_ERROR_STOP=1 -d $Database -f -
    if ($LASTEXITCODE) { throw "catalog check failed in $Database" }
    return $result
}
$data = Invoke-DrillSql water 'SHOW data_directory'
$parent = Split-Path ([IO.Path]::GetFullPath($Archive))
if ((Split-Path $parent -Leaf) -notmatch '^water-pg-[a-f0-9]{32}$' -or
    [IO.Path]::GetFullPath($data) -ne (Join-Path $parent 'data')) { throw 'temporary cluster required' }
if (Test-Path -LiteralPath $Archive) { throw 'archive already exists' }
createdb @connection -T template0 water_restore
if ($LASTEXITCODE) { throw 'must use a new restore target' }
Invoke-DrillSql water @"
BEGIN;
INSERT INTO modules(project_id,name,active_from) VALUES ('drill','source',now());
INSERT INTO endpoints(module_id,name,description,method,path,active_from)
VALUES (1,'read','fixture','GET','/read',now());
INSERT INTO definitions(namespace,code,kind,owner_ref,draft)
VALUES ('drill','test','fixture','owner','{}');
INSERT INTO definition_versions(definition_id,version_no,draft_rev,body,validation,digest,author_ref)
SELECT id,n,n,'{}','{}','digest-'||n,'owner' FROM definitions CROSS JOIN generate_series(1,2) n;
INSERT INTO bindings(version_id,scope_ref,dataset_code,source_ref,adapter,resource_ref,mapping,capabilities,digest)
SELECT id,'drill','test','source','http','/read','{}','{}',digest FROM definition_versions;
INSERT INTO publications(definition_id,version_id,scope_ref,effective_from,effective_to,action,actor_ref)
SELECT definition_id,id,'drill',now() - interval '1 day',now(),'publish','owner' FROM definition_versions WHERE version_no=2;
INSERT INTO publications(definition_id,version_id,scope_ref,effective_from,action,actor_ref)
SELECT definition_id,id,'drill',now(),'rollback','owner' FROM definition_versions WHERE version_no=1;
UPDATE endpoints SET type_publication_id=(SELECT id FROM publications WHERE action='publish'),
 attributes='{"extras":{"timeout":"25"}}' WHERE id=1;
INSERT INTO runs(publication_id,actor_ref,kind,as_of,request_snapshot,status)
SELECT id,'owner','drill',now(),'{}','completed' FROM publications WHERE action='rollback';
INSERT INTO evidence_refs(run_id,step_code,artifact_key,source_ref,coverage,artifact_ref,digest)
SELECT id,'check','receipt','source','{}','drill/fixture','fixture-digest' FROM runs;
INSERT INTO audit_events(actor_ref,action,target_kind,target_ref,request_id,outcome,detail)
SELECT 'owner','rollback','publication',id::text,'drill-rollback','ok','{}'
FROM publications WHERE action='rollback';
COMMIT;
"@
$verify = @"
SELECT row_to_json(t) FROM (
 SELECT 'ledger' AS kind,to_jsonb(x) AS body FROM water_migrations x
 UNION ALL SELECT 'module',to_jsonb(x) FROM modules x
 UNION ALL SELECT 'endpoint',to_jsonb(x) FROM endpoints x
 UNION ALL SELECT 'definition',to_jsonb(x) FROM definitions x
 UNION ALL SELECT 'version',to_jsonb(x) FROM definition_versions x
 UNION ALL SELECT 'binding',to_jsonb(x) FROM bindings x
 UNION ALL SELECT 'publication',to_jsonb(x) FROM publications x
 UNION ALL SELECT 'run',to_jsonb(x) FROM runs x
 UNION ALL SELECT 'evidence',to_jsonb(x) FROM evidence_refs x
 UNION ALL SELECT 'audit',to_jsonb(x) FROM audit_events x
) t ORDER BY kind,body;
"@
$attribute = Invoke-DrillSql water "SELECT attributes #>> '{extras,timeout}' FROM endpoints WHERE id=1"
if ($attribute -cne '25') { throw 'fixture endpoint attribute was lost' }
$linked = Invoke-DrillSql water "SELECT count(*) FROM evidence_refs e JOIN runs r ON r.id=e.run_id JOIN audit_events a ON a.target_ref=r.publication_id::text WHERE a.action='rollback'"
if ($linked -ne '1') { throw 'expected retained evidence and rollback audit' }
$before = Invoke-DrillSql water $verify
$partial = "$Archive.$([guid]::NewGuid().ToString('N')).partial"
pg_dump @connection -Fc --lock-wait-timeout=50s -d water -f $partial
if ($LASTEXITCODE) { throw 'pg_dump failed' }
[System.IO.File]::Move($partial, $Archive)
pg_restore @connection --single-transaction --exit-on-error -d water_restore $Archive
if ($LASTEXITCODE) { throw 'pg_restore failed' }
psql @connection -X -q -v ON_ERROR_STOP=1 -d water_restore -f sql/schema.sql -f sql/verify.sql
if ($LASTEXITCODE) { throw 'standalone schema replay on restored database failed' }
function Assert-DrillRejection([string]$Fault, [string]$Reason) {
    # Apply faults only in a transaction on the disposable restore target.
    # ON_ERROR_STOP disconnects on failure, rolling back all fixture DDL.
    $ErrorActionPreference = 'Continue'
    $output = psql @connection -X -qAt -v ON_ERROR_STOP=1 -d water_restore -c BEGIN -c $Fault -f sql/verify.sql -c ROLLBACK 2>&1
    if ($LASTEXITCODE -ne 3 -or ($output -join " ") -notmatch [regex]::Escape($Reason)) {
        throw "expected validation failure '$Reason', got $output"
    }
}
foreach ($table in 'modules','endpoints') {
    Assert-DrillRejection "ALTER TABLE public.$table ALTER COLUMN id RESTART WITH 1" "Water identity sequence behind: $table"
}
Assert-DrillRejection 'ALTER TABLE public.endpoints ALTER COLUMN id SET INCREMENT BY 2' 'Invalid Water identity sequence: endpoints'
Assert-DrillRejection 'DROP INDEX public.publications_one_open; CREATE INDEX publications_one_open ON public.publications(definition_id,scope_ref)' 'Invalid active publication index'
Assert-DrillRejection 'DROP INDEX public.publications_one_open; CREATE UNIQUE INDEX publications_one_open ON public.publications(definition_id,scope_ref) WHERE effective_to IS NOT NULL' 'Invalid active publication index'
Assert-DrillRejection 'ALTER TABLE public.endpoints DROP CONSTRAINT endpoint_attributes_check, ADD CONSTRAINT endpoint_attributes_check CHECK (attributes IS NULL OR type_publication_id IS NOT NULL) NOT VALID' 'Missing endpoint type migration'
Assert-DrillRejection 'ALTER TABLE public.modules ALTER COLUMN id SET CYCLE' 'Invalid Water identity sequence: modules'
Assert-DrillRejection 'ALTER TABLE public.modules ALTER COLUMN id SET GENERATED BY DEFAULT' 'Invalid Water identity column: modules'
Assert-DrillRejection 'ALTER TABLE public.modules ALTER COLUMN id SET MINVALUE 0; ALTER TABLE public.modules ALTER COLUMN id SET MAXVALUE 1' 'Water identity sequence exhausted: modules'
Assert-DrillRejection 'ALTER TABLE public.endpoints DROP CONSTRAINT endpoint_attributes_check, ADD CONSTRAINT endpoint_attributes_check CHECK (true)' 'Invalid endpoint attributes check'
Assert-DrillRejection 'ALTER TABLE public.endpoints DROP CONSTRAINT endpoints_module_id_fkey' 'Invalid endpoint reference: module_id'
Assert-DrillRejection 'ALTER TABLE public.endpoints DROP CONSTRAINT endpoints_type_publication_id_fkey' 'Invalid endpoint reference: type_publication_id'
$after = Invoke-DrillSql water_restore $verify
if (!$before -or ($before -join '|') -cne ($after -join '|')) { throw 'restored catalog differs' }
$active = Invoke-DrillSql water_restore 'SELECT b.digest FROM publications p JOIN bindings b ON p.version_id=b.version_id WHERE p.effective_to IS NULL'
if (@($active).Count -ne 1 -or $active -ne 'digest-1') { throw 'rollback was lost' }
$next = Invoke-DrillSql water_restore "INSERT INTO modules(project_id,name,active_from) VALUES ('drill','next',now()) RETURNING id"
if ($next -ne '2') { throw 'module sequence was lost' }
$endpoint = Invoke-DrillSql water_restore "INSERT INTO endpoints(module_id,name,description,method,path,active_from) VALUES (2,'next','fixture','GET','/next',now()) RETURNING id"
if ($endpoint -ne '2') { throw 'endpoint sequence was lost' }
Write-Output 'PASS catalog dump, restore, rollback binding, evidence, audit and both sequences'
