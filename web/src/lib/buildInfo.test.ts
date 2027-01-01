import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { formatBuildLabel, getAppBuildInfo, normalizeBuildCommit } from './buildInfo.ts';

describe('buildInfo', () => {
  it('shortens long hex commit SHAs and preserves -dirty suffix', () => {
    assert.equal(normalizeBuildCommit('483eed21796e07784f906879d08d24ec199605f4'), '483eed2');
    assert.equal(normalizeBuildCommit('483EED21796E0778-dirty'), '483eed2-dirty');
    assert.equal(normalizeBuildCommit('  abc1234\n'), 'abc1234');
    assert.equal(normalizeBuildCommit('-dirty'), '');
    assert.equal(normalizeBuildCommit('   '), '');
  });

  it('formats version and commit labels matching backend buildinfo', () => {
    assert.equal(
      formatBuildLabel('v1.8.0', '483eed21796e07784f906879d08d24ec199605f4'),
      'v1.8.0 (483eed2)',
    );
    assert.equal(formatBuildLabel('v1.8.0', ''), 'v1.8.0');
    assert.equal(formatBuildLabel('', '483eed2-dirty'), '483eed2-dirty');
    assert.equal(formatBuildLabel('483eed2', '483eed2'), '483eed2');
    assert.equal(formatBuildLabel('', ''), 'dev');
  });

  it('safely falls back to dev when Vite globals are undefined', () => {
    assert.deepEqual(getAppBuildInfo(), {
      version: '',
      commit: '',
      label: 'dev',
    });
  });
});
