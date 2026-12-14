import { defaultYunxinNativeImageRenderOption, isYunxinNativeImageModel, yunxinNativeImageDefaults, type UserModelCatalogItem, type UserModelEndpointType } from '../../api/contracts';
import { codexConfig, codexQualifiedModel } from './codex-setup';

export type GuideClient = 'openai' | 'codex' | 'claude-code';

export const guideClients: ReadonlyArray<{ id: GuideClient; label: string }> = [
  { id: 'openai', label: 'OpenAI 兼容 Chat / SDK' },
  { id: 'codex', label: 'Codex CLI / Responses' },
  { id: 'claude-code', label: 'Claude Code / Messages' },
];

const clientDetails: Record<GuideClient, {
  endpoint: UserModelEndpointType;
  path: string;
  baseURL: string;
  auth: string;
  format: string;
  snippet: string;
}> = {
  openai: {
    endpoint: 'openai', path: '/v1/chat/completions', baseURL: 'https://ztapi.vip/v1',
    auth: 'Authorization: Bearer YOUR_ZTAPI_API_KEY', format: 'Python / OpenAI SDK',
    snippet: [
      '# PowerShell: $env:ZTAPI_API_KEY = "YOUR_ZTAPI_API_KEY"',
      'import os',
      'from openai import OpenAI',
      '',
      'client = OpenAI(',
      '    api_key=os.environ["ZTAPI_API_KEY"],',
      '    base_url="https://ztapi.vip/v1",',
      ')',
      'response = client.chat.completions.create(',
      '    model="YOUR_MODEL_ID",',
      '    messages=[{"role": "user", "content": "YOUR_PROMPT"}],',
      ')',
      'print(response.choices[0].message.content)',
    ].join('\n'),
  },
  codex: {
    endpoint: 'openai-response', path: '/v1/responses', baseURL: 'https://ztapi.vip/v1',
    auth: 'Authorization: Bearer YOUR_ZTAPI_API_KEY', format: '~/.codex/config.toml',
    snippet: codexConfig('YOUR_MODEL_ID'),
  },
  'claude-code': {
    endpoint: 'anthropic', path: '/v1/messages', baseURL: 'https://ztapi.vip',
    auth: 'x-api-key: YOUR_ZTAPI_API_KEY', format: 'PowerShell / Claude Code',
    snippet: [
      '$env:ANTHROPIC_BASE_URL = "https://ztapi.vip"',
      '$env:ANTHROPIC_API_KEY = "YOUR_ZTAPI_API_KEY"',
      'Remove-Item Env:ANTHROPIC_AUTH_TOKEN -ErrorAction SilentlyContinue',
      'claude --model "YOUR_MODEL_ID"',
    ].join('\n'),
  },
};

const imageDetails = {
  ...clientDetails.openai,
  endpoint: 'images' as const,
  path: '/v1/images/generations',
};

type SetupModel = Pick<UserModelCatalogItem,
  'model_name' | 'modality' | 'supported_endpoint_types' | 'billing_unit' | 'supported_options'>;

type ClientSetup = Omit<(typeof clientDetails)[GuideClient], 'snippet'> & {
  status: 'verified' | 'declared' | 'unsupported' | 'unverified';
  message: string;
  snippet: string | null;
  editPath?: string;
};

function imageClientHeader(base64: boolean) {
  return [
    '# Install: python -m pip install -U openai',
    '# PowerShell: $env:ZTAPI_API_KEY = "YOUR_ZTAPI_API_KEY"',
    'import os',
    ...(base64 ? ['from base64 import b64decode', 'from pathlib import Path'] : []),
    'from openai import OpenAI',
    '',
    'client = OpenAI(',
    '    api_key=os.environ["ZTAPI_API_KEY"],',
    '    base_url="https://ztapi.vip/v1",',
    ')',
  ];
}

const savePngResponse = [
  'image = response.data[0].b64_json if response.data else None',
  'if not image:',
  '    raise RuntimeError("Expected b64_json image data")',
  'data = b64decode(image)',
  'if not data.startswith(b"\\x89PNG\\r\\n\\x1a\\n"):',
  '    raise RuntimeError("Expected PNG image data")',
  'Path("image.png").write_bytes(data)',
];

function imageSnippet(modelName: string, responseFormat: 'b64_json' | 'url', requestOptions: string[] = []) {
  const base64 = responseFormat === 'b64_json';
  return [
    ...imageClientHeader(base64),
    'response = client.images.generate(',
    `    model=${JSON.stringify(modelName)},`,
    '    prompt="A studio photograph of a white ceramic cup",',
    ...requestOptions,
    ')',
    ...(base64 ? savePngResponse : [
      'url = response.data[0].url if response.data else None',
      'if not url:',
      '    raise RuntimeError("Expected an image URL")',
      'print(url)',
    ]),
  ].join('\n');
}

function nativeImageEditSnippet(modelName: string, size: string, quality: string, sizes: string[], qualities: string[]) {
  return [
    ...imageClientHeader(true),
    '',
    'operation = "generate"  # Set to "edit" to use one PNG reference instead.',
    `model = ${JSON.stringify(modelName)}`,
    `size = ${JSON.stringify(size)}  # Request sizes: ${JSON.stringify(sizes)}`,
    `quality = ${JSON.stringify(quality)}  # Quality tiers: ${JSON.stringify(qualities)}`,
    '# Returned pixel dimensions may differ from the requested size.',
    'prompt = "A studio photograph of a white ceramic cup"',
    '',
    'if operation == "edit":',
    '    with Path("reference.png").open("rb") as reference:',
    '        response = client.images.edit(',
    '            model=model, prompt=prompt, size=size, quality=quality, n=1,',
    '            image=("reference.png", reference, "image/png"),',
    '        )',
    'else:',
    '    if operation != "generate":',
    '        raise ValueError("Set operation to generate or edit")',
    '    response = client.images.generate(',
    '        model=model, prompt=prompt, size=size, quality=quality, n=1,',
    '        response_format="b64_json",',
    '    )',
    '',
    ...savePngResponse,
  ].join('\n');
}

function nativeMultiReferenceSnippet(modelName: string, size: string, quality: string, sizes: string[]) {
  return [
    'import os',
    'from base64 import b64decode',
    'from concurrent.futures import FIRST_COMPLETED, ThreadPoolExecutor, wait',
    'from contextlib import ExitStack',
    'from pathlib import Path',
    'from openai import APIError, OpenAI',
    '',
    'client = OpenAI(api_key=os.environ["ZTAPI_API_KEY"],',
    '                base_url="https://ztapi.vip/v1", max_retries=0)',
    'count = 1  # 1 to 10 independent requests',
    'references = []  # For edits: ["reference.png", "photo.jpg", "layout.webp"]',
    'mime = {".png": "image/png", ".jpg": "image/jpeg",',
    '        ".jpeg": "image/jpeg", ".webp": "image/webp"}',
    'options = dict(',
    `    model=${JSON.stringify(modelName)},`,
    '    prompt="A studio photograph of a white ceramic cup",',
    `    size=${JSON.stringify(size)},  # Request sizes: ${JSON.stringify(sizes)}`,
    `    quality=${JSON.stringify(quality)}, n=1,`,
    ')',
    'if not 1 <= count <= 10 or len(references) > 10:',
    '    raise ValueError("Use 1 to 10 outputs and at most 10 reference files")',
    '',
    'def run_one(index):',
    '    if references:',
    '        with ExitStack() as stack:',
    '            paths = map(Path, references)',
    '            images = [(p.name, stack.enter_context(p.open("rb")),',
    '                       mime[p.suffix.lower()]) for p in paths]',
    '            response = client.images.edit(**options, image=images)',
    '    else:',
    '        response = client.images.generate(**options, response_format="b64_json")',
    ...savePngResponse.map((line) => `    ${line.replace('Path("image.png")', 'Path(f"image-{index:02}.png")')}`),
    '',
    'with ThreadPoolExecutor(max_workers=min(3, count)) as pool:',
    '    queue = iter(range(1, count + 1))',
    '    active = {}',
    '    stopped = False',
    '    while True:',
    '        while not stopped and len(active) < 3:',
    '            index = next(queue, None)',
    '            if index is None:',
    '                break',
    '            active[pool.submit(run_one, index)] = index',
    '        if not active:',
    '            break',
    '        done, _ = wait(active, return_when=FIRST_COMPLETED)',
    '        for job in done:',
    '            index = active.pop(job)',
    '            try:',
    '                job.result()',
    '            except APIError as exc:',
    '                code = getattr(exc, "code", None)',
    '                stopped |= code == "insufficient_balance"',
    '                print(f"Image {index} failed: {code or type(exc).__name__}")',
    '            except (OSError, ValueError, KeyError, RuntimeError) as exc:',
    '                print(f"Image {index} failed: {type(exc).__name__}")',
  ].join('\n');
}

function getImageClientSetup(model: SetupModel): ClientSetup {
  const options = model.supported_options;
  if (isYunxinNativeImageModel(model)) {
    const render = options?.render_options;
    const sizes = render ? [...new Set(render.map((option) => option.size))] : options?.sizes ?? [];
    const qualities = render ? [...new Set(render.map((option) => option.quality))] : options?.qualities ?? [];
    const preferred = render && defaultYunxinNativeImageRenderOption(render);
    const size = preferred?.size ?? (sizes.includes(yunxinNativeImageDefaults.size) ? yunxinNativeImageDefaults.size : sizes[0]);
    const quality = preferred?.quality ?? (qualities.includes(yunxinNativeImageDefaults.quality) ? yunxinNativeImageDefaults.quality : qualities[0]);
    const edit = options?.edit_input;
    if (options?.supports_edits === true && edit?.max_files === 10 &&
      [...edit.mime_types].sort().join(',') === 'image/jpeg,image/png,image/webp' &&
      options.min_count === 1 && options.max_count === 1 && options.response_formats?.includes('b64_json') && size && quality) {
      return {
        ...imageDetails, status: 'declared', editPath: '/v1/images/edits',
        message: `请求尺寸：${sizes.join(' / ')}；画质：${qualities.join(' / ')}。改图接受 1–10 张 PNG / JPEG / WebP（单张 ${edit.max_bytes / 1024 ** 2} MiB，合计 ${edit.max_total_bytes / 1024 ** 2} MiB）。每次请求生成 1 张 PNG；示例每批最多 10 张，同时最多 3 笔。实返像素可能与请求尺寸不同。`,
        snippet: nativeMultiReferenceSnippet(model.model_name, size, quality, sizes),
      };
    }
    if (options?.supports_edits === true && edit?.max_files === 1 && edit.mime_types.length === 1 &&
      edit.mime_types[0] === 'image/png' && options.min_count === 1 && options.max_count === 1 &&
      options.response_formats?.includes('b64_json') && size && quality) {
      return {
        ...imageDetails, status: 'declared', editPath: '/v1/images/edits',
        message: `目录已声明 Images 端点。请求尺寸：${sizes.join(' / ')}；画质：${qualities.join(' / ')}。每次生成或编辑 1 张，改图限单张 PNG（${Math.min(edit.max_bytes, edit.max_total_bytes) / (1024 * 1024)} MiB 以内）；返回 b64_json PNG。实返像素可能与请求尺寸不同。所选模型与客户端版本的完整兼容性仍未验证。`,
        snippet: nativeImageEditSnippet(model.model_name, size, quality, sizes, qualities),
      };
    }
  }
  if (isYunxinNativeImageModel(model) && (options?.sizes?.length ?? 0) <= 1 && (options?.qualities?.length ?? 0) <= 1) {
    return {
      ...imageDetails, status: 'declared' as const,
      message: '目录已声明 Images 端点；示例使用网关默认值（size=1024x1024、quality=low、n=1），从 b64_json 保存 PNG。所选模型与客户端版本的完整兼容性仍未验证。',
      snippet: imageSnippet(model.model_name, 'b64_json'),
    };
  }

  const render = options?.render_options;
  const size = render === undefined ? options?.sizes?.[0] : render[0]?.size;
  const quality = render === undefined ? options?.qualities?.[0] : render[0]?.quality;
  const n = options?.min_count;
  const formats = options?.response_formats;
  const format = formats?.includes('b64_json') ? 'b64_json' : formats?.includes('url') ? 'url' : null;
  if (!size || !quality || n === undefined || !Number.isInteger(n) || n < 1 || !format) {
    return {
      ...imageDetails, status: 'unverified' as const, snippet: null,
      message: '目录已声明 Images 端点，但缺少可用于示例的请求参数或返回格式；未提供 SDK 示例。',
    };
  }

  return {
    ...imageDetails, status: 'declared' as const,
    message: '目录已声明 Images 端点；示例显式传入账户目录声明的尺寸、质量、数量和返回格式。所选模型与客户端版本的完整兼容性仍未验证。',
    snippet: imageSnippet(model.model_name, format, [
      `    size=${JSON.stringify(size)},`, `    quality=${JSON.stringify(quality)},`,
      `    n=${n},`, `    response_format=${JSON.stringify(format)},`,
    ]),
  };
}

export function getClientSetup(model: SetupModel | undefined, client: GuideClient, codexRootNotice?: string): ClientSetup {
  if (client === 'openai' && model?.modality === 'image' && model.supported_endpoint_types.includes('images')) {
    return getImageClientSetup(model);
  }
  const details = clientDetails[client];
  let status: 'verified' | 'declared' | 'unsupported' | 'unverified';
  let message: string;
  if (!model) {
    status = 'unverified';
    message = '未验证：请选择当前账户目录中的模型。';
  } else if (model.modality !== 'text') {
    status = 'unsupported';
    message = '不支持此文本客户端配置：向量、图片和视频模型需使用各自专用端点，不能作为聊天或编码模型。';
  } else if (client === 'codex' && model.model_name === codexQualifiedModel
    && model.supported_endpoint_types.includes('openai')) {
    status = 'verified';
    message = '2026-11-01 已验收：Codex 0.165.0-alpha.1.2，Opus 5 完成默认工具声明下的搜索、网页读取、页内查找、引用和最终回复；仅覆盖此型号与验收版本。';
  } else if (client === 'codex' && model.model_name.toLowerCase().includes('opus')) {
    status = 'unverified';
    message = '未验证：该 Opus 型号没有对应的完整 Codex 验收记录，不能沿用其他型号的结论。';
  } else if (client === 'codex' && model.model_name === 'zt-kimi-k2.6'
    && model.supported_endpoint_types.includes('openai')) {
    status = 'verified';
    message = '2026-10-31 已验收：Codex 0.165.0-alpha.1.2，Kimi K2.6 经 Responses 转换完成工具往返、补丁写入和命令执行；不代表所有客户端版本或扩展能力。';
  } else if (client === 'claude-code' && model.model_name === 'zt-claude-sonnet-5'
    && model.supported_endpoint_types.includes('anthropic')) {
    status = 'verified';
    message = '已验收：Claude Code 2.1.312，Sonnet 5 经 Messages 完成读取、写入和工具往返；沿用 R3 验收证据，未宣称所有扩展能力。';
  } else if (model.supported_endpoint_types.includes(details.endpoint)) {
    status = 'declared';
    message = '目录已声明所需端点；所选模型与客户端版本的完整兼容性仍未验证。';
  } else if (client === 'codex' && model.supported_endpoint_types.includes('openai')) {
    status = 'unverified';
    message = '未验证：目录未声明 Responses；部分路由存在 Responses → Chat 转换，但不能据此推断所选模型支持 Codex。';
  } else {
    status = 'unsupported';
    message = '不支持此配置：当前模型目录未声明该客户端所需端点，请换用匹配的客户端；这不是对所有后端能力的判定。';
  }
  const snippet = model && (status === 'verified' || status === 'declared')
    ? client === 'codex' ? codexConfig(model.model_name, codexRootNotice) : details.snippet.replace('"YOUR_MODEL_ID"', () => client === 'claude-code'
      ? `'${model.model_name.replaceAll("'", "''")}'`
      : JSON.stringify(model.model_name))
    : null;
  return { ...details, status, message, snippet };
}
