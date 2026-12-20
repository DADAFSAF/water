# Only invoked on the disposable cluster owned by test-catalog.ps1.
param([Parameter(Mandatory)][int]$Port,[Parameter(Mandatory)][string]$Archive)
$ErrorActionPreference = 'Stop'
$connection = @('-h','127.0.0.1','-p',"$Port",'-U','water_admin')
function Invoke-DrillSql([string]$Database,[string]$Statement) {
    $result = psql @connection -X -qAt -v ON_ERROR_STOP=1 -d $Database -c $Statement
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
) t ORDER BY kind,body;
"@
$before = Invoke-DrillSql water $verify
pg_dump @connection -Fc -d water -f $Archive
if ($LASTEXITCODE) { throw 'pg_dump failed' }
pg_restore @connection --single-transaction --exit-on-error -d water_restore $Archive
if ($LASTEXITCODE) { throw 'pg_restore failed' }
psql @connection -X -q -v ON_ERROR_STOP=1 -d water_restore -f sql/schema.sql -f sql/verify.sql
if ($LASTEXITCODE) { throw 'standalone schema replay on restored database failed' }
$after = Invoke-DrillSql water_restore $verify
if (!$before -or ($before -join '|') -cne ($after -join '|')) { throw 'restored catalog differs' }
$active = Invoke-DrillSql water_restore 'SELECT b.digest FROM publications p JOIN bindings b ON p.version_id=b.version_id WHERE p.effective_to IS NULL'
if (@($active).Count -ne 1 -or $active -ne 'digest-1') { throw 'rollback was lost' }
$next = Invoke-DrillSql water_restore "INSERT INTO modules(project_id,name,active_from) VALUES ('drill','next',now()) RETURNING id"
if ($next -ne '2') { throw 'module sequence was lost' }
Write-Output 'PASS catalog dump, restore, rollback binding and sequence'
