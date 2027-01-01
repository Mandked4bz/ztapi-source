import { readFileSync } from 'node:fs';
import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const original = file => import(pathToFileURL(join(process.env.S89_RC88_SRC, file)));
const { readAccountCatalog } = await original('account-catalog.mjs');
const { readImageCatalog, prepareImageRequest, readImageResult } = await original('image-studio-contract.mjs');
const { catalogs, reference, results, jpeg } = JSON.parse(readFileSync(0, 'utf8'));
if (catalogs) {
  const user = catalogs['/api/user/models'];
  const accounts = readAccountCatalog(user);
  assert.equal(accounts.filter(m => m.id.startsWith('zt-gemini-')).length, 3);
  const ids = ['zt-nano-banana-2','zt-nano-banana-pro'];
  for (const [path, body] of Object.entries(catalogs)) {
    const rows = readImageCatalog(body);
    assert.deepEqual(rows.filter(row => ids.includes(row.id)).map(row => row.id).sort(), ids, path);
  }
  const requests = [];
  for (const model of readImageCatalog(user).filter(row => ids.includes(row.id))) {
    const caps = model.imageCapabilities;
    assert.equal(caps.max_input_bytes, 3145728);
    assert.equal(caps.max_input_files, 1);
    assert.throws(() => prepareImageRequest({ model, prompt:'cup', options:{quality:'high'} }));
    for (const images of [[], [{data:Buffer.from(reference,'base64'), width:256, height:3000, mimeType:'image/jpeg'}]]) {
      const wire = prepareImageRequest({model, prompt:'cup', images});
      assert.equal(wire.params.size,'1024x1024');
      assert.equal(wire.params.quality,'standard');
      assert.equal(wire.params.n,1);
      assert.equal(wire.path, images.length ? '/images/edits' : '/images/generations');
      requests.push({source:model.id.slice(3),path:wire.path,type:wire.headers['Content-Type'],body:Buffer.from(wire.body).toString('base64')});
    }
  }
  process.stdout.write(JSON.stringify(requests));
} else {
  for (const result of results) {
    const {images} = await readImageResult(Response.json(result), {
      inspectBitmap(bytes,mime) {
        assert.equal(mime,'image/jpeg');
        assert.ok(bytes.equals(Buffer.from(jpeg,'base64')));
        const sof = bytes.indexOf(Buffer.from([255,192]));
        assert.ok(sof>0);
        return {width:bytes.readUInt16BE(sof+7),height:bytes.readUInt16BE(sof+5)};
      }
    });
    assert.equal(images.length,1);
    assert.deepEqual([images[0].mimeType,images[0].width,images[0].height],['image/jpeg',1024,1024]);
  }
  process.stdout.write('OK');
}
