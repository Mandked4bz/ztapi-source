import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import YAML from 'yaml';

const workflowPath = '.github/workflows/ztapi-financial-ci.yml';

test('isolated MySQL waits for the actual authenticated test database, within a bound', () => {
  const bash = process.platform === 'win32' ? 'C:/Program Files/Git/bin/bash.exe' : 'bash';
  execFileSync(bash, ['tests/contracts/ci-local-mysql-readiness.sh'], { timeout: 30_000 });
});

test('both financial runners replay guarded Xcloud price sources and their settlements', () => {
  const job = YAML.parse(readFileSync(workflowPath, 'utf8')).jobs['financial-integrity'];
  const step = job.steps.find((s) => s.name === 'Verify guarded Xcloud prices and settlement');
  assert.ok(step, 'guarded quotation and refund tests must run in the financial job');
  assert.equal(step.if, undefined);
  assert.notEqual(step['continue-on-error'], true);
  assert.equal(step['working-directory'], 'server');
  assert.equal(step.run.trim(), "go test ./model ./service ./finance ./relay ./relay/channel ./cmd/ztapi-xcloud-r54-price -run '^Test(TokenQuotaGuard|ZTAPITokenGuard|R54Candidate|CandidatePriceCommand|GuardNativeClaude|TokenGuard)' -count=1 -timeout=5m");
});

test('financial CI executes the MySQL balance and USDT integration suites explicitly', () => {
  const source = readFileSync(workflowPath, 'utf8');
  const workflow = YAML.parse(source);
  const job = workflow.jobs['financial-integrity'];

  assert.equal(workflow.permissions.contents, 'read');
  assert.equal(job['runs-on'], '${{ github.repository == \'Mandked4bz/ztapi-source\' && \'ubuntu-24.04\' || fromJSON(\'["self-hosted","ztapi-local"]\') }}');
  assert.ok(job.steps.some((step) => step.run?.includes('start mysql ztapi_test_root_2026 ztapi_test')));
  assert.match(readFileSync('tools/ci-local-service.sh', 'utf8'), /--database="\$MYSQL_DATABASE"/);
  assert.match(source, /ZTAPI_BALANCE_LEDGER_MYSQL_TEST_DSN/);
  assert.match(source, /ZTAPI_USDT_MYSQL_TEST_DSN/);
  assert.match(source, /ZTAPI_REQUIRE_MYSQL_INTEGRATION:\s*true/);
  assert.match(source, /ztapi_test/);
  assert.match(source, /TestBalanceLedgerMySQLIntegration/);
  assert.match(source, /TestUSDT\.\*MySQL/);
	assert.match(source, /go test \.\/service -run '\^TestWalletFundingLedgerMySQLIntegration\$'/);
  assert.match(source, /-count=1/);
  assert.doesNotMatch(source, /ZTAPI_BALANCE_LEDGER_MYSQL_TEST_CONFIRM/);
});
