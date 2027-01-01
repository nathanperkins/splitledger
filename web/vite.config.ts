import { execFileSync } from 'node:child_process';
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

function runGit(args: string[]): string {
  try {
    return execFileSync('git', args, {
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
    }).trim();
  } catch {
    return '';
  }
}

function resolveBuildCommit(): string {
  const envCommit = (process.env.VITE_APP_COMMIT || process.env.APP_COMMIT || '').trim();
  if (envCommit) {
    return envCommit;
  }
  const sha = runGit(['rev-parse', '--short=7', 'HEAD']);
  if (!sha) {
    return '';
  }
  const dirty = runGit(['status', '--porcelain']) !== '';
  return dirty ? `${sha}-dirty` : sha;
}

function resolveBuildVersion(): string {
  const envVersion = (process.env.VITE_APP_VERSION || process.env.APP_VERSION || '').trim();
  if (envVersion) {
    return envVersion;
  }
  return runGit(['describe', '--tags', '--exact-match']);
}

const appCommit = resolveBuildCommit();
const appVersion = resolveBuildVersion();

export default defineConfig({
  plugins: [react()],
  define: {
    __APP_COMMIT__: JSON.stringify(appCommit),
    __APP_VERSION__: JSON.stringify(appVersion),
  },
  server: {
    proxy: {
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
});
