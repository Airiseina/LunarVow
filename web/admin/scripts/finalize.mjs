import { rename, writeFile } from 'node:fs/promises'
await rename(new URL('../../dist/index.html', import.meta.url), new URL('../../dist/app.html', import.meta.url))
await writeFile(new URL('../../dist/index.html', import.meta.url), '<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>LunarVow 管理面板</title><body><main><h1>LunarVow</h1><p>请先在 web/admin 执行 npm ci 与 npm run build，然后重新编译 Go 服务。</p></main></body></html>\n')
