import { copyFileSync, existsSync, mkdirSync, readdirSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const websiteDir = path.resolve(__dirname, '..');
const sourceDir = path.resolve(websiteDir, '..', 'docs', 'assets');
const targetDir = path.resolve(websiteDir, 'public', 'media');

const ALLOWED_EXTS = new Set(['.gif', '.png', '.jpg', '.jpeg', '.webp', '.svg', '.mp4', '.webm', '.vtt']);

mkdirSync(targetDir, { recursive: true });

if (!existsSync(sourceDir)) {
  console.warn(`[sync-assets] source directory missing: ${sourceDir}`);
  process.exit(0);
}

let copied = 0;
for (const entry of readdirSync(sourceDir, { withFileTypes: true })) {
  if (!entry.isFile()) continue;
  const ext = path.extname(entry.name).toLowerCase();
  if (!ALLOWED_EXTS.has(ext)) continue;
  copyFileSync(path.join(sourceDir, entry.name), path.join(targetDir, entry.name));
  copied++;
}

console.log(`[sync-assets] synced ${copied} media asset(s) -> public/media/`);
