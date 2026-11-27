import fs from 'fs';
import path from 'path';

const STITCH_SDK_PATH = '/Users/quhao/.npm-global/lib/node_modules/@_davideast/stitch-mcp/node_modules/@google/stitch-sdk/dist/src/index.js';
const { stitch } = await import(STITCH_SDK_PATH);

process.env.STITCH_API_KEY = 'AQ.Ab8RN6IlGH5W2XsM9O2hXyDp02gs7sDC8pDTfwwdN0drUpsqag';
const PROJECT_ID = '2358278214951517843';

const project = stitch.project(PROJECT_ID);
console.log(`Connecting to Stitch Project: ${PROJECT_ID}...`);

// 1. Upload UI prompt md
try {
  console.log('Uploading UI出图提示词-IPCheck Desktop.md...');
  const res = await project.upload('UI出图提示词-IPCheck Desktop.md');
  console.log('Uploaded UI出图提示词, id:', res[0]?.screenId);
} catch (e) {
  console.error('Failed to upload UI prompt md:', e.message);
}

// 2. Read unit_index.tsv
const lines = fs.readFileSync('.workbuddy/scripts/unit_index.tsv', 'utf-8').split('\n');
const shots = [];
for (const l of lines) {
  const parts = l.trim().split('\t');
  if (parts.length >= 4) {
    shots.push({
      seq: parseInt(parts[0]),
      sec: parts[1],
      title: parts[2],
      file: parts[3]
    });
  }
}

console.log(`Found ${shots.length} screenshot targets to upload.`);

// Check existing screens to avoid duplicates
const existingScreens = await project.screens();
const existingIds = new Set(existingScreens.map(s => s.id));
console.log(`Existing screens in project: ${existingScreens.length}`);

// Already uploaded files in previous steps
const alreadyDone = new Set(['概览.png', '节点管理.png', '检查任务-运行中.png', '趋势分析.png']);

// Upload with concurrency 3
const concurrency = 3;
let completed = alreadyDone.size;
let failed = 0;

async function uploadOne(target) {
  if (alreadyDone.has(target.file)) {
    return;
  }
  const filePath = path.join('03-原型开发/截图', target.file);
  if (!fs.existsSync(filePath)) {
    console.warn(`File not found: ${filePath}`);
    return;
  }
  try {
    const res = await project.upload(filePath);
    completed++;
    console.log(`[${completed}/${shots.length}] Uploaded: ${target.file} (id: ${res[0]?.screenId})`);
  } catch (e) {
    failed++;
    console.error(`[!] Failed ${target.file}:`, e.message);
  }
}

// Worker pool
const queue = [...shots];
async function worker() {
  while (queue.length > 0) {
    const item = queue.shift();
    if (item) await uploadOne(item);
  }
}

const workers = Array.from({ length: concurrency }, () => worker());
await Promise.all(workers);

console.log(`\nAll uploads completed! Success: ${completed}, Failed: ${failed}`);
