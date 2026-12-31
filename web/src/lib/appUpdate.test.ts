import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  APP_UPDATE_RELOAD_FALLBACK_MS,
  classifyBuildComparison,
  extractEntryScriptSrc,
  isNewerBuild,
  pickPreferredEntryScriptSrc,
} from './appUpdate.ts';

describe('extractEntryScriptSrc', () => {
  it('extracts standard Vite production module script src', () => {
    const html = `<!doctype html>
<html>
  <head>
    <script type="module" crossorigin src="/assets/index-D3aF9b12.js"></script>
    <link rel="stylesheet" crossorigin href="/assets/index-Abc123.css">
  </head>
  <body><div id="root"></div></body>
</html>`;
    assert.equal(extractEntryScriptSrc(html), '/assets/index-D3aF9b12.js');
  });

  it('handles reversed attribute order, single quotes, and multiline tags', () => {
    const html = `<script
      src='/assets/index-Next99.mjs'
      crossorigin
      type='module'
    ></script>`;
    assert.equal(extractEntryScriptSrc(html), '/assets/index-Next99.mjs');
  });

  it('prefers /assets/index-* over other module scripts under /assets/', () => {
    const html = [
      '<script type="module" src="/assets/preload-helper-111.js"></script>',
      '<script type="module" src="/assets/index-222.js"></script>',
    ].join('\n');
    assert.equal(extractEntryScriptSrc(html), '/assets/index-222.js');
  });

  it('falls back to non-index module script under /assets/ when no index-* script exists', () => {
    const html = '<script type="module" src="/assets/app-7f8e9d.js"></script>';
    assert.equal(extractEntryScriptSrc(html), '/assets/app-7f8e9d.js');
  });

  it('ignores Vite dev scripts, HTML comments, non-module scripts, data-src, and unsafe URLs', () => {
    const devHtml = `
      <script type="module" src="/@vite/client"></script>
      <script type="module" src="/src/main.tsx"></script>
    `;
    assert.equal(extractEntryScriptSrc(devHtml), null);

    const commented = '<!-- <script type="module" src="/assets/index-old.js"></script> -->';
    assert.equal(extractEntryScriptSrc(commented), null);

    const nonModule = '<script src="/assets/index-abc.js"></script>';
    assert.equal(extractEntryScriptSrc(nonModule), null);

    const dataAttr = '<script type="module" data-src="/assets/index-abc.js"></script>';
    assert.equal(extractEntryScriptSrc(dataAttr), null);

    const external =
      '<script type="module" src="https://evil.example/assets/index-abc.js"></script>';
    assert.equal(extractEntryScriptSrc(external), null);

    const traversal = '<script type="module" src="/assets/../secret.js"></script>';
    assert.equal(extractEntryScriptSrc(traversal), null);

    const queryOrHash = '<script type="module" src="/assets/index-abc.js?foo=1"></script>';
    assert.equal(extractEntryScriptSrc(queryOrHash), null);
  });
});

describe('isNewerBuild', () => {
  const buildAHtml = '<script type="module" crossorigin src="/assets/index-aaa111.js"></script>';
  const buildBHtml = '<script type="module" crossorigin src="/assets/index-bbb222.js"></script>';
  const devHtml = '<script type="module" src="/src/main.tsx"></script>';

  it('returns true when both entry scripts are valid /assets/ paths and differ', () => {
    assert.equal(isNewerBuild('/assets/index-aaa111.js', buildBHtml), true);
  });

  it('returns false when entry scripts match', () => {
    assert.equal(isNewerBuild('/assets/index-aaa111.js', buildAHtml), false);
  });

  it('returns false when either current or fetched entry script is missing or non-asset', () => {
    assert.equal(isNewerBuild(null, buildBHtml), false);
    assert.equal(isNewerBuild('', buildBHtml), false);
    assert.equal(isNewerBuild('/src/main.tsx', buildBHtml), false);
    assert.equal(isNewerBuild('/assets/index-aaa111.js', devHtml), false);
    assert.equal(
      isNewerBuild('/assets/index-aaa111.js', '<html><body>Offline</body></html>'),
      false,
    );
    assert.equal(isNewerBuild('/assets/index-aaa111.js', ''), false);
  });
});

describe('pickPreferredEntryScriptSrc', () => {
  it('prefers /assets/index-* and ignores invalid entries', () => {
    assert.equal(
      pickPreferredEntryScriptSrc([
        null,
        '/src/main.tsx',
        '/assets/preload-111.js',
        '/assets/index-222.js',
      ]),
      '/assets/index-222.js',
    );
    assert.equal(
      pickPreferredEntryScriptSrc([
        '/assets/vendor-111.js',
        'https://evil.example/assets/index-999.js',
      ]),
      '/assets/vendor-111.js',
    );
    assert.equal(pickPreferredEntryScriptSrc([null, undefined, '/@vite/client']), null);
  });
});

describe('classifyBuildComparison', () => {
  const buildAHtml = '<script type="module" crossorigin src="/assets/index-aaa111.js"></script>';
  const buildBHtml = '<script type="module" crossorigin src="/assets/index-bbb222.js"></script>';
  const devHtml = '<script type="module" src="/src/main.tsx"></script>';

  it('returns same when current and fetched entry scripts match', () => {
    assert.equal(classifyBuildComparison('/assets/index-aaa111.js', buildAHtml), 'same');
  });

  it('returns newer when both entry scripts are valid and differ', () => {
    assert.equal(classifyBuildComparison('/assets/index-aaa111.js', buildBHtml), 'newer');
  });

  it('returns unknown when either entry script is missing or invalid', () => {
    assert.equal(classifyBuildComparison(null, buildBHtml), 'unknown');
    assert.equal(classifyBuildComparison('', buildBHtml), 'unknown');
    assert.equal(classifyBuildComparison('/src/main.tsx', buildBHtml), 'unknown');
    assert.equal(classifyBuildComparison('/assets/index-aaa111.js', devHtml), 'unknown');
    assert.equal(classifyBuildComparison('/assets/index-aaa111.js', ''), 'unknown');
  });
});

describe('APP_UPDATE_RELOAD_FALLBACK_MS', () => {
  it('gives waiting workers 4 seconds to complete SKIP_WAITING before forced reload', () => {
    assert.equal(APP_UPDATE_RELOAD_FALLBACK_MS, 4_000);
  });
});
