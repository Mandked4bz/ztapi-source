import { CheckCircle2, ChevronDown, ChevronUp, CircleAlert, CircleDollarSign, Check, Copy, Download, FilePlus2, Image as ImageIcon, ImagePlus, Images, MessageCircle, Paperclip, Play, Plus, RefreshCw, RotateCcw, Send, Settings2, Sparkles, Video as VideoIcon, X } from 'lucide-react';
import { ChangeEvent, type ClipboardEvent, DragEvent as ReactDragEvent, FormEvent, PointerEvent as ReactPointerEvent, useCallback, useEffect, useId, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { apiClient, getAuthSession, getAuthSessionExpiryMs, getAuthSessionLifecycle, subscribeAuthSession } from '../../api/client';
import { defaultYunxinNativeImageRenderOption, isYunxinNativeImageModel, parseUserLogPage, parseUserModelCatalog, type UserModelCatalogItem, type UserModelSupportedOptions } from '../../api/contracts';
import {
  PlaygroundClientError,
  PLAYGROUND_VISION_MAX_IMAGES,
  PLAYGROUND_VISION_MIME_TYPES,
  playgroundClient,
  serializePlaygroundChatRequest,
  type PlaygroundChatResult,
  type PlaygroundImageInput,
  type PlaygroundImageResult,
  type PlaygroundVideoTask,
} from '../../api/playground';
import { useLocale } from '../../i18n/locale';
import { copyTextToClipboard } from '../../utils/clipboard';
import { imageDownloadName, inlineImageURL, safeImageURL } from '../../utils/image-url';
import { markModelSelected } from '../onboarding/onboarding';
import { useWorkbenchKeys } from './useWorkbenchKeys';
import { useVideoTask } from './useVideoTask';
import { useVisionAttachments } from './useVisionAttachments';
import { approvedImageRequests, estimateImagePromptTokens, referenceImagePixels, validatePartialImageRequest } from './image-sale-policy';
import { ImageBatchSummary, ImageWorkbenchResult, type ImageBatchProgress } from './ImageWorkbenchResult';
import { IMAGE_SCENARIOS, NATIVE_IMAGE_CONCURRENCY, NATIVE_IMAGE_MAX_COUNT, NATIVE_REFERENCE_MAX_SIDE, readNativeReferenceDimensions, type ImageScenario } from './native-image-tools';
import './image-sale-workbench.css';

type PlaygroundMode = 'text' | 'image' | 'video';

const defaultPrompt = '';
const imageDefaultPrompt = '';
const videoDefaultPrompt = '';
type ReferenceImage = {
  file: File;
  pixels?: number;
  nativeDimensionsChecked?: boolean;
  previewUrl: string;
  objectUrl?: string;
};

type ImageEditInput = NonNullable<UserModelSupportedOptions['edit_input']>;
type ImageHistoryEntry = { sequence: number; index: number; result: PlaygroundImageResult; scenario?: ImageScenario };
type ImageBatchControl = Pick<ImageBatchProgress, 'sequence' | 'total' | 'stop' | 'sent'>;

const imageQualityLabels: Record<string, string> = {
  low: '快速 · 标准 (low)',
  medium: '均衡 · 高清 (medium)',
  high: '精绘 · 超清 (high)',
};

function defaultPromptForMode(mode: PlaygroundMode) {
  if (mode === 'image') return imageDefaultPrompt;
  if (mode === 'video') return videoDefaultPrompt;
  return defaultPrompt;
}

function isWorkbenchModel(item: UserModelCatalogItem) {
  if (item.modality === 'text') return item.supported_endpoint_types.includes('openai');
  if (item.modality === 'image') return item.supported_endpoint_types.includes('images');
  if (item.modality === 'video') return item.supported_endpoint_types.includes('video-tasks');
  return false;
}

function modeForModel(item: UserModelCatalogItem): PlaygroundMode | null {
  return item.modality === 'text' || item.modality === 'image' || item.modality === 'video' ? item.modality : null;
}

function testErrorMessage(error: unknown) {
  if (error instanceof PlaygroundClientError) {
    switch (error.kind) {
      case 'insufficient_balance':
        return '余额不足，请先充值后再测试。';
      case 'model_unavailable':
        return '当前模型暂不可用，请更换模型或稍后再试。';
      case 'rate_limited':
        return '请求较多，请稍后再试。';
      case 'request_too_large':
        return '完整聊天请求（含历史和图片）超过 4 MiB，未发送。草稿和历史记录已保留。';
      case 'vision_unavailable':
        return '当前模型未确认支持图片输入。';
      case 'invalid_vision_images':
        return '图片附件无效，未发送请求。';
      case 'unauthorized':
        return '登录状态已失效，请重新登录。';
      case 'invalid_response':
      case 'unknown':
        break;
    }
  }
  return '测试请求失败，请稍后重试。';
}

function nativeImageBatchExample(command: string, count: number, editInput?: ImageEditInput) {
  return [
    'export ZTAPI_API_KEY="YOUR_ZTAPI_API_KEY"',
    '',
    '# API sizes: 1024x1024 / 1024x1536 / 1536x1024. Browser crops are not API sizes.',
    ...(editInput ? [`# Up to ${editInput.max_files} ${referenceFormats(editInput.mime_types)} references. Repeat -F image=... for each file.`] : []),
    `count=${count} # 1..10 billable requests; each sends n=1.`,
    'request_one() {',
    ...command.split('\n').map((line) => `  ${line}`),
    '}',
    '',
    '# Up to three concurrent requests. Stop after a wave with a failed request.',
    'for ((start=1; start<=count; start+=3)); do',
    '  pids=()',
    '  for ((i=start; i<start+3 && i<=count; i++)); do',
    '    request_one > "image-$i.json" &',
    '    pids+=("$!")',
    '  done',
    '  failed=0',
    '  for pid in "${pids[@]}"; do wait "$pid" || failed=1; done',
    '  if ((failed)); then break; fi',
    'done',
  ].join('\n');
}

function codeExample(mode: PlaygroundMode, model: string, size: string, duration: number, imageOptions?: {
  quality: string; responseFormat: string; native?: { count: number; editInput?: ImageEditInput };
}) {
  const selectedModel = model || 'YOUR_MODEL_ID';
  if (mode === 'image') {
    const native = imageOptions?.native;
    if (imageOptions && native?.editInput) {
      const fileExamples = [
        ['image/png', 'reference.png'], ['image/jpeg', 'reference.jpg'], ['image/webp', 'reference.webp'],
      ].filter(([mime]) => native.editInput?.mime_types.includes(mime)).slice(0, native.editInput.max_files);
      const command = [
        'curl --fail-with-body https://ztapi.vip/v1/images/edits \\',
        '  -H "Authorization: Bearer $ZTAPI_API_KEY" \\',
        `  -F "model=${selectedModel}" \\`,
        '  -F "prompt=编辑参考图" \\',
        `  -F "size=${size}" \\`,
        `  -F "quality=${imageOptions.quality}" \\`,
        '  -F "n=1"',
        ...fileExamples.map(([mime, filename]) => `  -F "image=@${filename};type=${mime}"`),
      ].join('\n');
      const continued = command.split('\n').map((line, index, lines) =>
        index < lines.length - 1 && !line.endsWith('\\') ? `${line} \\` : line).join('\n');
      return nativeImageBatchExample(continued, native.count, native.editInput);
    }
    const command = `curl ${native ? '--fail-with-body ' : ''}https://ztapi.vip/v1/images/generations \\
  -H "Authorization: Bearer $ZTAPI_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${selectedModel}",
    "prompt": "一只在雨中的橘猫",
    "size": "${size}",
    "quality": "${imageOptions?.quality || 'low'}",
    "response_format": "${imageOptions?.responseFormat || 'b64_json'}",
    "n": 1
  }'`;
    return native ? nativeImageBatchExample(command, native.count) : `export ZTAPI_API_KEY="YOUR_ZTAPI_API_KEY"\n\n${command}`;
  }
  if (mode === 'video') {
    return `export ZTAPI_API_KEY="YOUR_ZTAPI_API_KEY"

curl https://ztapi.vip/v1/video/generations \\
  -H "Authorization: Bearer $ZTAPI_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${selectedModel}",
    "prompt": "镜头缓慢推进一片森林",
    "size": "${size}",
    "duration": ${duration}
  }'`;
  }
  return `export ZTAPI_API_KEY="YOUR_ZTAPI_API_KEY"

curl https://ztapi.vip/v1/chat/completions \\
  -H "Authorization: Bearer $ZTAPI_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${selectedModel}",
    "messages": [{"role": "user", "content": "你好"}]
  }'`;
}

function firstOption(options: UserModelSupportedOptions | undefined, key: 'sizes' | 'qualities' | 'response_formats' | 'resolutions') {
  return options?.[key]?.[0] ?? '';
}

type ImageRenderOption = NonNullable<UserModelSupportedOptions['render_options']>[number];

function imagePresentationFromSize(size: string, quality = '') {
  if (size === 'auto') return { aspect_ratio: 'auto', resolution: 'auto' };
  const [rawWidth, rawHeight] = size.split('x');
  const width = Number(rawWidth);
  const height = Number(rawHeight);
  if (!Number.isInteger(width) || !Number.isInteger(height) || width <= 0 || height <= 0) {
    return { aspect_ratio: size, resolution: 'custom' };
  }
  let left = width;
  let right = height;
  while (right !== 0) {
    [left, right] = [right, left % right];
  }
  const resolutionFromQuality = ['1k', '2k', '4k'].includes(quality.toLowerCase()) ? quality.toUpperCase() : '';
  return {
    aspect_ratio: `${width / left}:${height / left}`,
    resolution: resolutionFromQuality || `${Math.ceil(Math.max(width, height) / 1024)}K`,
  };
}

function getImageRenderOptions(options: UserModelSupportedOptions | undefined, separateQuality = false): ImageRenderOption[] {
  if (options?.render_options !== undefined && options.render_options.length > 0) {
    return options.render_options;
  }
  const seenPresentation = new Set<string>();
  return (options?.sizes ?? []).flatMap((size) => (options?.qualities ?? []).map((quality) => ({
      ...imagePresentationFromSize(size, quality),
      size,
      quality,
    })).filter((option) => {
      if (separateQuality) return true;
      const key = `${option.aspect_ratio}\u0000${option.resolution}`;
      if (seenPresentation.has(key)) return false;
      seenPresentation.add(key);
      return true;
    }));
}

function videoStatusLabel(status: PlaygroundVideoTask['status']) {
  switch (status) {
    case 'queued':
      return '视频任务已提交，正在等待上游处理。';
    case 'processing':
      return '视频正在生成。';
    case 'succeeded':
      return '视频已生成';
    case 'failed':
      return '视频生成失败';
    default:
      return '任务状态未知，请手动查询。';
  }
}

function imageSource(image: PlaygroundImageResult['images'][number]) {
  return safeImageURL(image.url) ?? inlineImageURL(image.b64_json);
}

function formatBytes(value: number) {
  if (value >= 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MiB`;
  if (value >= 1024) return `${Math.max(1, Math.round(value / 1024))} KiB`;
  return `${value} B`;
}

function revokeReferencePreview(reference: ReferenceImage) {
  if (reference.objectUrl !== undefined && typeof URL.revokeObjectURL === 'function') {
    URL.revokeObjectURL(reference.objectUrl);
  }
}

function createReferencePreview(file: File): ReferenceImage {
  if (typeof URL.createObjectURL === 'function') {
    const objectUrl = URL.createObjectURL(file);
    return { file, previewUrl: objectUrl, objectUrl };
  }
  return { file, previewUrl: `data:${file.type || 'application/octet-stream'};base64,` };
}

function imageEditCapability(item: UserModelCatalogItem | null): ImageEditInput | null {
  if (item?.modality !== 'image' || item.supported_options?.supports_edits !== true) return null;
  return item.supported_options.edit_input ?? null;
}

function referenceFormats(mimeTypes: readonly string[]) {
  const labels: Record<string, string> = { 'image/png': 'PNG', 'image/jpeg': 'JPG', 'image/webp': 'WebP' };
  return mimeTypes.map((mime) => labels[mime] ?? mime).join('、');
}

function referenceValidationError(
  existing: ReferenceImage[],
  files: File[],
  limits: ImageEditInput,
) {
  if (existing.length + files.length > limits.max_files) {
    return `最多上传 ${limits.max_files} 张参考图。`;
  }
  for (const file of files) {
    if (!limits.mime_types.includes(file.type)) {
      return `不支持 ${file.type || '未知'} 格式，请上传 ${referenceFormats(limits.mime_types)}。`;
    }
    if (file.size > limits.max_bytes) {
      return `${file.name} 超过单张 ${formatBytes(limits.max_bytes)} 的大小限制。`;
    }
  }
  const totalBytes = existing.reduce((total, item) => total + item.file.size, 0) + files.reduce((total, file) => total + file.size, 0);
  if (totalBytes > limits.max_total_bytes) {
    return `参考图总大小不能超过 ${formatBytes(limits.max_total_bytes)}。`;
  }
  return '';
}

type PlaygroundPageProps = {
  initialMode?: PlaygroundMode;
  workbench?: boolean;
};

type TextConversationMessage = {
  role: 'user' | 'assistant';
  content: string;
};

type TextConversation = {
  id: string;
  title: string;
  model: string;
  updatedAt: number;
  messages: TextConversationMessage[];
};

const TEXT_CONVERSATIONS_STORAGE_PREFIX = 'ztapi:workbench:text-conversations:v1:';
const MAX_TEXT_CONVERSATIONS = 20;

// Presentation budgets only: draft, history, storage and requests always retain the original text.
const LONG_TEXT_INLINE_LENGTH = 12_000;
const LONG_TEXT_PREVIEW_LENGTH = 2_000;

function TextMessageContent({ content, assistant }: { content: string; assistant: boolean }) {
  const { t } = useLocale();
  const [expanded, setExpanded] = useState(false);
  const readerID = useId();
  const long = content.length > LONG_TEXT_INLINE_LENGTH;
  const preview = long ? `${content.slice(0, LONG_TEXT_PREVIEW_LENGTH).replace(/[\uD800-\uDBFF]$/, '')}…` : content;
  const previewStyle = long ? { maxHeight: 192, overflow: 'auto' } as const : undefined;

  return <>
    {long && <span>{t('长消息预览')}</span>}
    {assistant
      ? <div className="zt-workbench__answer" style={previewStyle}>{preview}</div>
      : <p style={previewStyle}>{preview}</p>}
    {long && <>
      <button
        aria-controls={readerID}
        aria-expanded={expanded}
        className="console-button console-button--secondary"
        style={{ alignSelf: assistant ? 'flex-start' : 'flex-end' }}
        type="button"
        onClick={() => setExpanded((current) => !current)}
      >
        {expanded ? <ChevronUp aria-hidden="true" size={15} /> : <ChevronDown aria-hidden="true" size={15} />}
        {t(expanded ? '收起完整消息' : '展开完整消息')}
      </button>
      {expanded && <textarea
        aria-label={t('完整消息')}
        id={readerID}
        readOnly
        rows={10}
        spellCheck={false}
        style={{ boxSizing: 'border-box', width: '100%', minWidth: 0, height: 192, minHeight: 96, maxHeight: 320, overflow: 'auto', resize: 'vertical', padding: 12, border: '1px solid var(--border)', borderRadius: 6, background: 'var(--input)', color: 'var(--text)', fontFamily: 'monospace', fontSize: 14, lineHeight: 1.7 }}
        value={content}
        wrap="off"
      />}
    </>}
  </>;
}

function textConversationsStorageKey(userID: number | undefined) {
  return userID === undefined ? '' : `${TEXT_CONVERSATIONS_STORAGE_PREFIX}${userID}`;
}

function isTextConversationMessage(value: unknown): value is TextConversationMessage {
  if (typeof value !== 'object' || value === null) return false;
  const candidate = value as Partial<TextConversationMessage>;
  return (candidate.role === 'user' || candidate.role === 'assistant') && typeof candidate.content === 'string';
}

function readTextConversations(userID: number | undefined): { conversations: TextConversation[]; writable: boolean } {
  const key = textConversationsStorageKey(userID);
  if (key === '' || typeof window === 'undefined') return { conversations: [], writable: false };
  try {
    const raw = window.localStorage.getItem(key);
    if (raw === null) return { conversations: [], writable: true };
    const stored: unknown = JSON.parse(raw);
    if (!Array.isArray(stored)) return { conversations: [], writable: false };
    const valid = stored.every((value): value is TextConversation => {
        if (typeof value !== 'object' || value === null) return false;
        const candidate = value as Partial<TextConversation>;
        return typeof candidate.id === 'string' && typeof candidate.title === 'string' &&
          typeof candidate.model === 'string' && typeof candidate.updatedAt === 'number' && Number.isFinite(candidate.updatedAt) &&
          Array.isArray(candidate.messages) && candidate.messages.length > 0 && candidate.messages.every(isTextConversationMessage);
      });
    return valid
      ? { conversations: (stored as TextConversation[]).slice(0, MAX_TEXT_CONVERSATIONS), writable: true }
      : { conversations: [], writable: false };
  } catch {
    return { conversations: [], writable: false };
  }
}

function writeTextConversations(userID: number | undefined, conversations: TextConversation[]) {
  const key = textConversationsStorageKey(userID);
  if (key === '' || typeof window === 'undefined') return false;
  try {
    window.localStorage.setItem(key, JSON.stringify(conversations.slice(0, MAX_TEXT_CONVERSATIONS)));
    return true;
  } catch {
    // An unavailable localStorage must not block a paid request.
    return false;
  }
}

function createTextConversationID() {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  return `text-${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

function textConversationTitle(prompt: string) {
  return prompt.trim().replace(/\s+/g, ' ').slice(0, 48) || '新的文本对话';
}

export function PlaygroundPage({ initialMode = 'text', workbench = false }: PlaygroundPageProps) {
  const { t } = useLocale();
  const [searchParams] = useSearchParams();
  const [models, setModels] = useState<UserModelCatalogItem[]>([]);
  const [catalogStatus, setCatalogStatus] = useState<'loading' | 'ready' | 'error'>('loading');
  const [catalogOwnerID, setCatalogOwnerID] = useState<number>();
  const [mode, setMode] = useState<PlaygroundMode>(initialMode);
  const [modelByMode, setModelByMode] = useState<Record<PlaygroundMode, string>>({ text: '', image: '', video: '' });
  const [promptByMode, setPromptByMode] = useState<Record<PlaygroundMode, string>>({
    text: defaultPromptForMode('text'),
    image: defaultPromptForMode('image'),
    video: defaultPromptForMode('video'),
  });
  const [requestStatus, setRequestStatus] = useState<'idle' | 'sending' | 'success' | 'error'>('idle');
  const [chatResult, setChatResult] = useState<PlaygroundChatResult | null>(null);
  const [imageResult, setImageResult] = useState<PlaygroundImageResult | null>(null);
  const [billedAmount, setBilledAmount] = useState<number | null>(null);
  const [elapsedMs, setElapsedMs] = useState<number | null>(null);
  const [errorMessage, setErrorMessage] = useState('');
  const [copyState, setCopyState] = useState<'idle' | 'success' | 'error'>('idle');
  const [imageSize, setImageSize] = useState('');
  const [imageQuality, setImageQuality] = useState('');
  const [imageCount, setImageCount] = useState(1);
  const [imageResponseFormat, setImageResponseFormat] = useState('url');
  const [imageHistory, setImageHistory] = useState<ImageHistoryEntry[]>([]);
  const [imageRatio, setImageRatio] = useState<ImageScenario['ratio']>('1:1');
  const [imageBatch, setImageBatch] = useState<ImageBatchProgress | null>(null);
  const [imageBatchBusy, setImageBatchBusy] = useState(false);
  const [referenceReading, setReferenceReading] = useState(false);
  const [videoSize, setVideoSize] = useState('');
  const [videoDuration, setVideoDuration] = useState(5);
  const [videoStartedAt, setVideoStartedAt] = useState<number | null>(null);
  const [textAttachmentName, setTextAttachmentName] = useState('');
  const [textAttachmentError, setTextAttachmentError] = useState('');
  const [textConversations, setTextConversations] = useState<TextConversation[]>([]);
  const [activeTextConversationID, setActiveTextConversationID] = useState<string | null>(null);
  const [textHistoryReady, setTextHistoryReady] = useState(!workbench || initialMode !== 'text');
  const [textHistoryOwnerID, setTextHistoryOwnerID] = useState<number | undefined>();
  const [textHistoryWritable, setTextHistoryWritable] = useState(false);
  const [textHistoryWarning, setTextHistoryWarning] = useState('');
  const [referenceImages, setReferenceImages] = useState<ReferenceImage[]>([]);
  const [referenceError, setReferenceError] = useState('');
  const textAttachmentInput = useRef<HTMLInputElement>(null);
  const visionInput = useRef<HTMLInputElement>(null);
  const referenceInput = useRef<HTMLInputElement>(null);
  const referenceImagesRef = useRef<ReferenceImage[]>([]);
  const referenceRead = useRef<symbol | null>(null);
  const activeImageBatch = useRef<ImageBatchControl | null>(null);
  const requestSequence = useRef(0);
  const textAttachmentSequence = useRef(0);

  const model = modelByMode[mode];
  const modeModels = useMemo(
    () => models.filter((item) => modeForModel(item) === mode),
    [mode, models],
  );
  const selectedCatalog = useMemo(
    () => modeModels.find((item) => item.model_name === model) ?? null,
    [model, modeModels],
  );
  const partialSale = selectedCatalog?.image_sale?.version === 2 ? selectedCatalog.image_sale : undefined;
  const selectedOptions = useMemo(() => {
    const options = selectedCatalog?.supported_options;
    return partialSale && options ? { ...options, min_count: 1, max_count: 1 } : options;
  }, [selectedCatalog, partialSale]);
  const perImage = selectedCatalog?.billing_unit === 'usd_per_image' && selectedCatalog.modality === 'image';
  const nativeModel = !partialSale && (isYunxinNativeImageModel(selectedCatalog) || perImage);
  const nativeTiers = nativeModel && !perImage &&
    ((selectedOptions?.sizes?.length ?? 0) > 1 || (selectedOptions?.qualities?.length ?? 0) > 1);
  const nativeBatch = nativeTiers && !partialSale && selectedOptions?.min_count === 1 && selectedOptions.max_count === 1;
  const isEditingImage = referenceImages.length > 0;
  const catalogImageRenderOptions = useMemo(
    () => getImageRenderOptions(selectedOptions, nativeTiers),
    [selectedOptions, nativeTiers],
  );
  const initialImageRenderOption = nativeTiers
    ? defaultYunxinNativeImageRenderOption(catalogImageRenderOptions)
    : catalogImageRenderOptions[0];
  const optionAllowedRequests = partialSale ? undefined : selectedOptions?.allowed_requests;
  const imageRenderOptions = useMemo(() => {
    if (partialSale) {
      return catalogImageRenderOptions.filter((option) => approvedImageRequests(partialSale, isEditingImage)
        .some((r) => r.size === option.size && r.quality === option.quality));
    }
    if (optionAllowedRequests && optionAllowedRequests.length > 0) {
      const op = isEditingImage ? 'edit' : 'generation';
      return catalogImageRenderOptions.filter((option) => optionAllowedRequests
        .some((r) => r.image_operation === op && r.size === option.size && r.quality === option.quality && r.resolution === option.resolution));
    }
    return catalogImageRenderOptions;
  }, [catalogImageRenderOptions, partialSale, optionAllowedRequests, isEditingImage]);
  const selectedImageRenderOption = useMemo(
    () => imageRenderOptions.find((option) => option.size === imageSize && option.quality === imageQuality) ??
      (nativeTiers ? defaultYunxinNativeImageRenderOption(imageRenderOptions) : imageRenderOptions[0]),
    [imageQuality, imageRenderOptions, imageSize, nativeTiers],
  );
  const requestImageSize = nativeTiers ? selectedImageRenderOption?.size ?? '' : imageSize;
  const requestImageQuality = nativeTiers ? selectedImageRenderOption?.quality ?? '' : imageQuality;
  const scenarios = useMemo(() => IMAGE_SCENARIOS.flatMap((item) => {
    const directNative = imageRenderOptions.find((option) => option.aspect_ratio === item.ratio);
    if (directNative && 'crop' in item) {
      const nativeScenario = { ratio: item.ratio, label: item.label };
      return [{ ...nativeScenario, size: directNative.size } as (typeof IMAGE_SCENARIOS)[number]];
    }
    return imageRenderOptions.some((option) => option.size === item.size) ? [item] : [];
  }), [imageRenderOptions]);
  const scenario = nativeTiers ? scenarios.find((item) => item.size === requestImageSize && item.ratio === imageRatio) ??
    scenarios.find((item) => item.size === requestImageSize && !('crop' in item)) : undefined;
  const imageAspectRatios = useMemo(
    () => [...new Set(imageRenderOptions.map((option) => option.aspect_ratio))],
    [imageRenderOptions],
  );
  const imageResolutions = useMemo(() => {
    if (!partialSale && perImage && selectedImageRenderOption) {
      return [...new Set(
        imageRenderOptions
          .filter((option) => option.aspect_ratio === selectedImageRenderOption.aspect_ratio)
          .map((option) => option.resolution),
      )];
    }
    return [...new Set(imageRenderOptions.map((option) => option.resolution))];
  }, [imageRenderOptions, partialSale, perImage, selectedImageRenderOption]);
  const rawEditInput = imageEditCapability(selectedCatalog);
  const editInput = useMemo(() => rawEditInput && (partialSale || nativeModel)
    ? { ...rawEditInput, max_files: partialSale ? 1 : Math.min(rawEditInput.max_files, NATIVE_IMAGE_MAX_COUNT) }
    : rawEditInput, [rawEditInput, partialSale, nativeModel]);
  const hideImageFormat = selectedOptions?.response_formats?.length === 1 && selectedOptions.response_formats[0] === 'b64_json';
  const example = useMemo(() => selectedCatalog === null || catalogStatus !== 'ready' ? '' : codeExample(
    mode, model,
    mode === 'image' ? requestImageSize || firstOption(selectedOptions, 'sizes') : videoSize || firstOption(selectedOptions, 'resolutions'),
    selectedOptions?.duration_seconds?.includes(videoDuration) ? videoDuration : selectedOptions?.duration_seconds?.[0] ?? 0,
    {
      quality: selectedImageRenderOption?.quality || firstOption(selectedOptions, 'qualities'),
      responseFormat: selectedOptions?.response_formats?.includes(imageResponseFormat) ? imageResponseFormat : firstOption(selectedOptions, 'response_formats'),
      native: nativeBatch ? { count: imageCount, editInput: isEditingImage ? editInput ?? undefined : undefined } : undefined,
    },
  ), [catalogStatus, requestImageSize, selectedImageRenderOption, imageResponseFormat, mode, model,
    nativeBatch, imageCount, isEditingImage, editInput, selectedCatalog, selectedOptions, videoDuration, videoSize]);
  const prompt = promptByMode[mode];
  const userID = useSyncExternalStore(subscribeAuthSession, getAuthSession, getAuthSession)?.user.id;
  const authLifecycle = useSyncExternalStore(subscribeAuthSession, getAuthSessionLifecycle, getAuthSessionLifecycle);
  const canAttachImages = mode === 'text' && userID !== undefined && catalogOwnerID === userID &&
    catalogStatus === 'ready' && selectedCatalog?.supports_vision === true;
  const vision = useVisionAttachments(canAttachImages ? `${authLifecycle}:${model}` : null);
  const keys = useWorkbenchKeys(userID);
  const video = useVideoTask(userID, mode === 'video', workbench, keys.canQuery);
  const videoTask = video.task;
  const canRun = keys.canSubmit && catalogOwnerID === userID && catalogStatus === 'ready' && selectedCatalog !== null && (mode !== 'video' || !video.pending);
  const imageBlocked = referenceReading || imageBatchBusy;
  const textHistoryIsCurrent = textHistoryReady && userID !== undefined && textHistoryOwnerID === userID;
  const visibleTextConversations = textHistoryIsCurrent ? textConversations : [];
  const activeTextConversation = visibleTextConversations.find((conversation) => conversation.id === activeTextConversationID) ?? null;

  function setPrompt(nextPrompt: string | ((current: string) => string)) {
    setPromptByMode((current) => ({
      ...current,
      [mode]: typeof nextPrompt === 'function' ? nextPrompt(current[mode]) : nextPrompt,
    }));
  }

  function setImageRenderOption(option: ImageRenderOption | undefined) {
    if (option === undefined) return;
    setImageSize(option.size);
    setImageQuality(option.quality);
  }

  function handleImageAspectRatioChange(nextAspectRatio: string) {
    const option = imageRenderOptions.find((candidate) => candidate.aspect_ratio === nextAspectRatio && candidate.resolution === selectedImageRenderOption?.resolution)
      ?? imageRenderOptions.find((candidate) => candidate.aspect_ratio === nextAspectRatio);
    setImageRenderOption(option);
  }

  function handleImageResolutionChange(nextResolution: string) {
    const option = imageRenderOptions.find((candidate) => candidate.resolution === nextResolution && candidate.aspect_ratio === selectedImageRenderOption?.aspect_ratio)
      ?? imageRenderOptions.find((candidate) => candidate.resolution === nextResolution);
    setImageRenderOption(option);
  }

  useEffect(() => {
    if ((partialSale || optionAllowedRequests) && !imageRenderOptions.some((r) => r.size === imageSize && r.quality === imageQuality)) {
      setImageRenderOption(imageRenderOptions[0]);
    }
  }, [partialSale, optionAllowedRequests, imageRenderOptions, imageSize, imageQuality]);

  const updateReferenceImages = useCallback((update: (current: ReferenceImage[]) => ReferenceImage[]) => {
    const next = update(referenceImagesRef.current);
    referenceImagesRef.current = next;
    setReferenceImages(next);
  }, []);

  useEffect(() => {
    requestSequence.current += 1;
    textAttachmentSequence.current += 1;
    setRequestStatus('idle');
    setChatResult(null);
    setImageResult(null);
    setImageHistory([]);
    setVideoStartedAt(null);
    setBilledAmount(null);
    setElapsedMs(null);
    setErrorMessage('');
    setPromptByMode({ text: '', image: '', video: '' });
    setTextAttachmentName('');
    setTextAttachmentError('');
    updateReferenceImages((current) => {
      current.forEach(revokeReferencePreview);
      return [];
    });
    setReferenceError('');
    setImageBatch(null);
    referenceRead.current = null;
    setReferenceReading(false);
  }, [userID, authLifecycle, updateReferenceImages]);

  useEffect(() => {
    textAttachmentSequence.current += 1;
  }, [mode]);

  useEffect(() => {
    if (!workbench) {
      setTextHistoryReady(true);
      return;
    }
    setTextHistoryReady(false);
    const restored = readTextConversations(userID);
    setTextConversations(restored.conversations);
    setActiveTextConversationID(restored.conversations[0]?.id ?? null);
    setTextHistoryOwnerID(userID);
    setTextHistoryWritable(restored.writable);
    setTextHistoryWarning(restored.writable ? '' : '此浏览器的聊天记录暂时无法读取，原记录未覆盖。');
    setTextHistoryReady(true);
  }, [userID, workbench]);

  useEffect(() => {
    if (!workbench || !textHistoryIsCurrent || !textHistoryWritable) return;
    const saved = writeTextConversations(userID, textConversations);
    setTextHistoryWarning(saved ? '' : '聊天记录未能保存到此浏览器，刷新后可能丢失。');
  }, [textConversations, textHistoryIsCurrent, textHistoryWritable, userID, workbench]);

  useEffect(() => () => {
    requestSequence.current += 1;
    referenceRead.current = null;
    activeImageBatch.current = null;
    referenceImagesRef.current.forEach(revokeReferencePreview);
  }, []);

  useEffect(() => {
    let active = true;
    setCatalogStatus('loading');
    setModels([]);
    setModelByMode({ text: '', image: '', video: '' });
    void apiClient
      .getResponse<unknown>('/user/models')
      .then(parseUserModelCatalog)
      .then((catalog) => {
        if (!active) return;
        const workbenchModels = catalog.catalog.filter(isWorkbenchModel);
        const requested = searchParams.get('model');
        const next: Record<PlaygroundMode, string> = { text: '', image: '', video: '' };
        (['text', 'image', 'video'] as PlaygroundMode[]).forEach((candidateMode) => {
          const candidates = workbenchModels.filter((item) => modeForModel(item) === candidateMode);
          const requestedModel = candidateMode === initialMode ? requested : null;
          next[candidateMode] = requestedModel || candidates[0]?.model_name || '';
        });
        setModels(workbenchModels);
        setModelByMode(next);
        setMode(initialMode);
        setCatalogStatus('ready');
        setCatalogOwnerID(userID);
        const selected = next.text || next.image || next.video;
        if (selected !== '' && userID !== undefined) markModelSelected(userID);
      })
      .catch(() => {
        if (active) setCatalogStatus('error');
      });
    return () => {
      active = false;
    };
  }, [initialMode, searchParams, userID]);

  useEffect(() => {
    if (mode === 'image') {
      setImageRenderOption(initialImageRenderOption);
      setImageRatio('1:1');
      setImageResponseFormat(firstOption(selectedOptions, 'response_formats'));
      setImageCount(Math.max(1, selectedOptions?.min_count ?? 1));
    }
    if (mode === 'video') {
      setVideoSize(firstOption(selectedOptions, 'resolutions'));
      setVideoDuration(selectedOptions?.duration_seconds?.[0] ?? 5);
    }
  }, [mode, selectedCatalog, selectedOptions, initialImageRenderOption]);

  const loadBilling = useCallback(async (requestID: string, sequence: number) => {
    if (requestID === '') return;
    const ownerID = getAuthSession()?.user.id;
    try {
      const query = new URLSearchParams({ p: '1', page_size: '1', request_id: requestID });
      const page = parseUserLogPage(await apiClient.get<unknown>(`/log/self?${query.toString()}`));
      if (sequence !== requestSequence.current || ownerID !== getAuthSession()?.user.id) return;
      const log = page.items.find((item) => item.request_id === requestID);
      setBilledAmount(log?.billed_amount ?? null);
    } catch {
      // The result remains useful when the asynchronous log is not ready yet.
    }
  }, []);

  useEffect(() => {
    if (mode !== 'video' || requestStatus === 'sending' || videoTask?.status !== 'succeeded') return;
    setElapsedMs(videoStartedAt === null ? null : Math.max(0, Math.round(performance.now() - videoStartedAt)));
    void loadBilling(videoTask.request_id, requestSequence.current);
  }, [loadBilling, mode, requestStatus, videoStartedAt, videoTask]);

  function clearResults() {
    requestSequence.current += 1;
    textAttachmentSequence.current += 1;
    setRequestStatus('idle');
    setChatResult(null);
    setImageResult(null);
    setImageBatch(null);
    referenceRead.current = null;
    setReferenceReading(false);
    setVideoStartedAt(null);
    setBilledAmount(null);
    setElapsedMs(null);
    setErrorMessage('');
    setTextAttachmentError('');
    vision.clear();
  }

  function handleModeChange(nextMode: PlaygroundMode) {
    if (nextMode === mode) return;
    clearResults();
    if (mode === 'image' && nextMode !== 'image') {
      updateReferenceImages((current) => {
        current.forEach(revokeReferencePreview);
        return [];
      });
      setReferenceError('');
    }
    if (nextMode !== 'text') setActiveTextConversationID(null);
    setMode(nextMode);
    setPromptByMode((current) => ({ ...current, [nextMode]: defaultPromptForMode(nextMode) }));
  }

  function handleModelChange(nextModel: string) {
    clearResults();
    if (mode === 'image') {
      const nextCatalog = models.find((item) => item.model_name === nextModel) ?? null;
      const nextEditInput = imageEditCapability(nextCatalog);
      const nextNeedsNativeDimensions = (isYunxinNativeImageModel(nextCatalog) || nextCatalog?.billing_unit === 'usd_per_image') && nextCatalog?.image_sale?.version !== 2;
      if (nextEditInput === null || referenceValidationError([], referenceImages.map((reference) => reference.file), nextEditInput) !== '' ||
        (nextNeedsNativeDimensions && referenceImages.some((reference) => !reference.nativeDimensionsChecked))) {
        updateReferenceImages((current) => {
          current.forEach(revokeReferencePreview);
          return [];
        });
        setReferenceError(nextEditInput === null ? '当前模型不支持参考图，已清除已选文件。' : '当前模型的参考图限制更严格，已清除不兼容文件。');
      }
    }
    setModelByMode((current) => ({ ...current, [mode]: nextModel }));
    const userID = getAuthSession()?.user.id;
    if (userID !== undefined) markModelSelected(userID);
  }

  function resetImageForm() {
    clearResults();
    setPrompt('');
    updateReferenceImages((current) => {
      current.forEach(revokeReferencePreview);
      return [];
    });
    setReferenceError('');
    setImageRenderOption(initialImageRenderOption);
    setImageRatio('1:1');
    setImageResponseFormat(firstOption(selectedOptions, 'response_formats'));
    setImageCount(Math.max(1, selectedOptions?.min_count ?? 1));
  }

  async function addReferenceImages(files: File[]) {
    const owner = getAuthSession()?.user.id;
    const lifecycle = getAuthSessionLifecycle();
    const sequence = requestSequence.current;
    if (files.length === 0 || owner === undefined || owner !== userID || lifecycle !== authLifecycle || activeImageBatch.current) return;
    if (referenceRead.current !== null) return;
    if (editInput === null) {
      setReferenceError('当前模型不支持参考图。');
      return;
    }
    const validationError = referenceValidationError(referenceImagesRef.current, files, editInput);
    if (validationError !== '') {
      setReferenceError(validationError);
      return;
    }
    const read = Symbol();
    const isCurrent = () => referenceRead.current === read && owner === getAuthSession()?.user.id &&
      lifecycle === getAuthSessionLifecycle() && sequence === requestSequence.current;
    referenceRead.current = read;
    const pixels: number[] = [];
    setReferenceError('');
    if (partialSale || nativeModel) setReferenceReading(true);
    try {
      if (partialSale || nativeModel) {
        // Decode in order so ten full-size references do not allocate bitmaps all at once.
        for (const file of files) {
          if (partialSale) {
            const area = await referenceImagePixels(file);
            if (!isCurrent()) return;
            if (area <= 0 || area > 4194304) {
              setReferenceError('参考图最多 4194304 像素。');
              return;
            }
            pixels.push(area);
          } else {
            const { width, height } = await readNativeReferenceDimensions(file);
            if (!isCurrent()) return;
            if (perImage && width * height > 16_000_000) {
              setReferenceError('参考图最多 16000000 像素。');
              return;
            }
            if (width < 1 || height < 1 || width > NATIVE_REFERENCE_MAX_SIDE || height > NATIVE_REFERENCE_MAX_SIDE) {
              setReferenceError(`${file.name} 的宽高均不得超过 4096 像素。`);
              return;
            }
          }
        }
      }
      if (!isCurrent()) return;
      const error = referenceValidationError(referenceImagesRef.current, files, editInput);
      if (error) { setReferenceError(error); return; }
      updateReferenceImages((current) => [...current, ...files.map((file, index) => ({
        ...createReferencePreview(file), ...(partialSale ? { pixels: pixels[index] } : {}),
        ...(nativeModel ? { nativeDimensionsChecked: true } : {}),
      }))]);
    } catch {
      if (isCurrent()) setReferenceError('无法读取参考图像素，未添加文件。');
    } finally {
      if (referenceRead.current === read) {
        referenceRead.current = null;
        setReferenceReading(false);
      }
    }
  }

  function handleReferenceImages(event: ChangeEvent<HTMLInputElement>) {
    const files = Array.from(event.target.files ?? []);
    event.target.value = '';
    addReferenceImages(files);
  }

  function handleReferenceDrop(event: ReactDragEvent<HTMLElement>) {
    event.preventDefault();
    addReferenceImages(Array.from(event.dataTransfer.files));
  }

  function handleReferencePaste(event: ClipboardEvent<HTMLElement>) {
    if (!nativeModel || editInput === null || requestStatus === 'sending') return;
    const clipboard = event.clipboardData;
    if (!clipboard) return;
    const files = Array.from(clipboard.files ?? []).filter((file) => file.type.startsWith('image/'));
    const images = files.length ? files : Array.from(clipboard.items ?? [])
      .filter((item) => item.kind === 'file' && item.type.startsWith('image/'))
      .map((item) => item.getAsFile()).filter((file): file is File => file !== null);
    if (images.length === 0) return;
    if (!clipboard.getData('text/plain')) event.preventDefault();
    void addReferenceImages(images);
  }

  function removeReferenceImage(index: number) {
    updateReferenceImages((current) => current.filter((reference, referenceIndex) => {
      if (referenceIndex !== index) return true;
      revokeReferencePreview(reference);
      return false;
    }));
  }

  function handleVisionFiles(event: ChangeEvent<HTMLInputElement>) {
    const files = Array.from(event.target.files ?? []);
    event.target.value = '';
    if (requestStatus !== 'sending') void vision.add(files);
  }

  function handleVisionPaste(event: ClipboardEvent<HTMLTextAreaElement>) {
    const clipboard = event.clipboardData;
    if (!clipboard) return;
    const files = Array.from(clipboard.files ?? []).filter((file) => file.type.startsWith('image/'));
    const images = files.length > 0 ? files : Array.from(clipboard.items ?? [])
      .filter((item) => item.kind === 'file' && item.type.startsWith('image/'))
      .map((item) => item.getAsFile()).filter((file): file is File => file !== null);
    if (images.length === 0) return;
    // A mixed clipboard still gets its normal text insertion at the cursor.
    if (!clipboard.getData('text/plain')) event.preventDefault();
    if (requestStatus !== 'sending') void vision.add(images);
  }

  function updateImageBatch(sequence: number, update: (batch: ImageBatchProgress) => ImageBatchProgress) {
    setImageBatch((batch) => batch?.sequence === sequence ? update(batch) : batch);
  }

  function stopImageBatch() {
    const batch = activeImageBatch.current;
    if (!batch || batch.stop || batch.sent === batch.total) return;
    batch.stop = 'manual';
    updateImageBatch(batch.sequence, (progress) => ({ ...progress, stop: 'manual' }));
  }

  async function submitNativeImageBatch(ownerID: number, input: PlaygroundImageInput, files: File[], requestedScenario: ImageScenario | undefined) {
    if (activeImageBatch.current || authLifecycle !== getAuthSessionLifecycle() ||
      !Number.isInteger(imageCount) || imageCount < 1 || imageCount > NATIVE_IMAGE_MAX_COUNT) return;

    const sequence = ++requestSequence.current;
    const batch: ImageBatchControl = { sequence, total: imageCount, sent: 0, stop: null };
    const isCurrent = () => sequence === requestSequence.current && authLifecycle === getAuthSessionLifecycle() &&
      ownerID === getAuthSession()?.user.id;
    activeImageBatch.current = batch;
    setImageBatchBusy(true);
    setImageBatch({ ...batch, completed: 0, failed: 0, bills: {}, running: true });
    setImageResult(null);
    setRequestStatus('sending');
    setErrorMessage('');
    let succeeded = 0;
    let failed = 0;

    function stopDispatch(reason: NonNullable<ImageBatchControl['stop']>) {
      if (batch.stop === null) {
        batch.stop = reason;
        updateImageBatch(sequence, (progress) => ({ ...progress, stop: reason }));
      }
    }

    async function recordBill(requestID: string) {
      if (!requestID || !isCurrent() || (getAuthSessionExpiryMs() ?? 0) <= Date.now()) return;
      try {
        const query = new URLSearchParams({ p: '1', page_size: '1', request_id: requestID });
        const page = parseUserLogPage(await apiClient.get<unknown>(`/log/self?${query.toString()}`));
        if (!isCurrent()) return;
        const billed = page.items.find((item) => item.request_id === requestID && item.status === 'success');
        if (billed) updateImageBatch(sequence, (progress) => ({
          ...progress, bills: { ...progress.bills, [requestID]: billed.billed_amount },
        }));
      } catch {
        // A missing or delayed log is unknown, not zero, and never holds a worker slot.
      }
    }

    async function worker() {
      while (batch.sent < batch.total && !batch.stop && isCurrent()) {
        if ((getAuthSessionExpiryMs() ?? 0) <= Date.now()) {
          stopDispatch('auth');
          return;
        }
        const index = batch.sent++;
        updateImageBatch(sequence, (progress) => ({ ...progress, sent: progress.sent + 1 }));
        try {
          const result = files.length === 0
            ? await playgroundClient.imageGeneration(input)
            : await playgroundClient.imageEdit(files, input);
          if (!isCurrent()) return;
          succeeded += 1;
          setImageResult(result);
          setImageHistory((history) => [
            ...history, { sequence, index, result, scenario: requestedScenario },
          ].sort((left, right) => right.sequence - left.sequence || left.index - right.index).slice(0, NATIVE_IMAGE_MAX_COUNT));
          void recordBill(result.request_id);
        } catch (error) {
          if (!isCurrent()) return;
          failed += 1;
          if (error instanceof PlaygroundClientError && error.kind === 'insufficient_balance') stopDispatch('balance');
          if (error instanceof PlaygroundClientError && error.kind === 'unauthorized') stopDispatch('auth');
          if (failed === 1) setErrorMessage(testErrorMessage(error));
          updateImageBatch(sequence, (progress) => ({ ...progress, failed: progress.failed + 1 }));
        }
        updateImageBatch(sequence, (progress) => ({ ...progress, completed: progress.completed + 1 }));
      }
    }

    try {
      if ((getAuthSessionExpiryMs() ?? 0) <= Date.now()) {
        stopDispatch('auth');
        return;
      }
      const keyReady = await keys.refresh();
      if (!isCurrent() || batch.stop) return;
      if (!keyReady) {
        setImageBatch(null);
        return;
      }
      await Promise.all(Array.from({ length: Math.min(NATIVE_IMAGE_CONCURRENCY, batch.total) }, worker));
    } finally {
      if (activeImageBatch.current === batch) {
        activeImageBatch.current = null;
        setImageBatchBusy(false);
      }
      if (isCurrent()) {
        updateImageBatch(sequence, (progress) => ({ ...progress, running: false }));
        setRequestStatus(succeeded ? 'success' : failed && !batch.stop ? 'error' : 'idle');
      }
    }
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const normalizedPrompt = mode === 'text' || (mode === 'image' && nativeModel) ? prompt : prompt.trim();
    if (requestStatus === 'sending' || !canRun || prompt.trim() === '') return;
    if (userID === undefined || userID !== getAuthSession()?.user.id) return;
    if (workbench && mode === 'text' && !textHistoryIsCurrent) return;
    if (mode === 'text' && vision.reading) return;
    if (mode === 'image' && (referenceRead.current || activeImageBatch.current)) return;
    if (mode === 'image' && nativeTiers && !selectedImageRenderOption) return;

    if (mode === 'image' && isEditingImage) {
      const validation = editInput === null ? '当前模型不支持参考图。'
        : referenceValidationError([], referenceImages.map((reference) => reference.file), editInput);
      if (validation) { setReferenceError(validation); return; }
      if (nativeModel && referenceImages.some((reference) => !reference.nativeDimensionsChecked)) {
        setReferenceError('参考图尺寸未验证，请重新添加。');
        return;
      }
    }
    if (mode === 'image' && partialSale) {
      const validation = validatePartialImageRequest(partialSale, { size: imageSize, quality: imageQuality,
          count: imageCount, prompt: normalizedPrompt,
          references: referenceImages.map((r) => r.pixels ?? 0) });
      if (validation) { setErrorMessage(validation); setRequestStatus('error'); return; }
      if (userID !== getAuthSession()?.user.id) return;
    }
    if (mode === 'image' && nativeBatch) {
      const files = referenceImages.map(({ file }) => file);
      await submitNativeImageBatch(userID, {
        model, prompt: normalizedPrompt, size: requestImageSize, quality: requestImageQuality, n: 1,
        ...(files.length === 0 ? { response_format: firstOption(selectedOptions, 'response_formats') } : {}),
      }, files, scenario);
      return;
    }

    const chatInput = {
      model,
      prompt: normalizedPrompt,
      ...(workbench ? { history: activeTextConversation?.messages ?? [] } : {}),
      ...(mode === 'text' && vision.attachments.length > 0 ? {
        supportsVision: canAttachImages,
        imageDataUrls: vision.attachments.map((image) => image.dataUrl),
      } : {}),
    };
    if (mode === 'text') {
      try {
        serializePlaygroundChatRequest(chatInput);
      } catch (error) {
        setErrorMessage(testErrorMessage(error));
        setRequestStatus('error');
        return;
      }
    }

    const visionVersion = vision.version();
    const sequence = ++requestSequence.current;
    textAttachmentSequence.current += 1;
    const startedAt = performance.now();
    setRequestStatus('sending');
    setChatResult(null);
    setImageResult(null);
    setVideoStartedAt(null);
    setBilledAmount(null);
    setElapsedMs(null);
    setErrorMessage('');
    try {
      const keyReady = await keys.refresh();
      if (sequence !== requestSequence.current || userID !== getAuthSession()?.user.id) return;
      if (!keyReady) {
        setRequestStatus('idle');
        return;
      }
      if (mode === 'text') {
        if (chatInput.imageDataUrls && (visionVersion !== vision.version() || authLifecycle !== getAuthSessionLifecycle())) {
          setRequestStatus('idle');
          return;
        }
        const value = await playgroundClient.chat(chatInput);
        if (sequence !== requestSequence.current || userID !== getAuthSession()?.user.id) return;
        if (chatInput.imageDataUrls && (visionVersion !== vision.version() || authLifecycle !== getAuthSessionLifecycle())) {
          setRequestStatus('idle');
          return;
        }
        vision.clear();
        setElapsedMs(Math.max(0, Math.round(performance.now() - startedAt)));
        setChatResult(value);
        if (workbench) {
          const conversationID = activeTextConversationID ?? createTextConversationID();
          setTextConversations((current) => {
            const existing = current.find((conversation) => conversation.id === conversationID);
            const nextConversation: TextConversation = existing === undefined
              ? {
                id: conversationID,
                title: textConversationTitle(normalizedPrompt),
                model,
                updatedAt: Date.now(),
                messages: [
                  { role: 'user', content: normalizedPrompt },
                  { role: 'assistant', content: value.text },
                ],
              }
              : {
                ...existing,
                model,
                updatedAt: Date.now(),
                messages: [
                  ...existing.messages,
                  { role: 'user', content: normalizedPrompt },
                  { role: 'assistant', content: value.text },
                ],
              };
            return [nextConversation, ...current.filter((conversation) => conversation.id !== conversationID)].slice(0, MAX_TEXT_CONVERSATIONS);
          });
          setActiveTextConversationID(conversationID);
          setPrompt('');
          setTextAttachmentName('');
        }
        setRequestStatus('success');
        await loadBilling(value.request_id, sequence);
        return;
      }
      if (mode === 'image') {
        const input = {
          model,
          prompt: normalizedPrompt,
          ...(requestImageSize === '' ? {} : { size: requestImageSize }),
          ...(requestImageQuality === '' ? {} : { quality: requestImageQuality }),
          n: imageCount,
          ...(referenceImages.length === 0 && imageResponseFormat !== '' ? { response_format: imageResponseFormat } : {}),
        };
        const value = referenceImages.length === 0
          ? await playgroundClient.imageGeneration(input)
          : await playgroundClient.imageEdit(referenceImages.map((reference) => reference.file), input);
        if (sequence !== requestSequence.current || userID !== getAuthSession()?.user.id) return;
        setElapsedMs(Math.max(0, Math.round(performance.now() - startedAt)));
        setImageResult(value);
        setImageHistory((current) => [{ sequence, index: 0, result: value, scenario }, ...current].slice(0, 6));
        setRequestStatus('success');
        await loadBilling(value.request_id, sequence);
        return;
      }
      const value = await playgroundClient.createVideo({
        model,
        prompt: normalizedPrompt,
        ...(videoSize === '' ? {} : { size: videoSize }),
        duration: videoDuration,
      });
      if (sequence !== requestSequence.current || userID !== getAuthSession()?.user.id) return;
      setVideoStartedAt(startedAt);
      video.accept(value, model);
      if (value.status === 'succeeded') {
        setElapsedMs(Math.max(0, Math.round(performance.now() - startedAt)));
        setRequestStatus('success');
        await loadBilling(value.request_id, sequence);
      } else if (value.status === 'failed') {
        setErrorMessage('视频生成失败。');
        setRequestStatus('error');
      } else {
        setRequestStatus('idle');
      }
    } catch (error) {
      if (sequence !== requestSequence.current || userID !== getAuthSession()?.user.id) return;
      setElapsedMs(Math.max(0, Math.round(performance.now() - startedAt)));
      setErrorMessage(mode === 'video' && (!(error instanceof PlaygroundClientError) || error.kind === 'unknown' || error.kind === 'invalid_response')
        ? '视频提交结果未确认，请先查看使用日志，避免重复提交。'
        : testErrorMessage(error));
      setRequestStatus('error');
    }
  }

  async function copyExample() {
    if (example === '') return;
    setCopyState('idle');
    try {
      await copyTextToClipboard(example);
      setCopyState('success');
    } catch {
      setCopyState('error');
    }
  }

  function handleWorkbenchPointerMove(event: ReactPointerEvent<HTMLDivElement>) {
    if (event.pointerType === 'touch' || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;
    const root = event.currentTarget;
    const bounds = root.getBoundingClientRect();
    root.style.setProperty('--zt-pointer-x', `${event.clientX - bounds.left}px`);
    root.style.setProperty('--zt-pointer-y', `${event.clientY - bounds.top}px`);
    root.style.setProperty('--zt-pointer-opacity', '1');
  }

  function handleWorkbenchPointerLeave(event: ReactPointerEvent<HTMLDivElement>) {
    event.currentTarget.style.setProperty('--zt-pointer-opacity', '0');
  }

  async function handleTextAttachment(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    event.target.value = '';
    if (file === undefined) return;
    const sequence = ++textAttachmentSequence.current;
    if (file.size > 1024 * 1024) {
      setTextAttachmentError('文本附件超过 1 MiB，未读取文件，草稿和历史记录已保留。');
      return;
    }
    const ownerSession = getAuthSession();
    try {
      const content = await file.text();
      if (sequence !== textAttachmentSequence.current || ownerSession !== getAuthSession()) return;
      const attachment = `\n\n[附件：${file.name}]\n${content}`;
      setPrompt((current) => `${current}${attachment}`);
      setTextAttachmentName(file.name);
      setTextAttachmentError('');
    } catch {
      if (sequence !== textAttachmentSequence.current || ownerSession !== getAuthSession()) return;
      setTextAttachmentName('附件读取失败');
    }
  }

  function startTextConversation() {
    clearResults();
    setActiveTextConversationID(null);
    setPrompt('');
    setTextAttachmentName('');
  }

  function openTextConversation(conversationID: string) {
    clearResults();
    setActiveTextConversationID(conversationID);
    setPrompt('');
    setTextAttachmentName('');
  }

  const availableModes = (['text', 'image', 'video'] as PlaygroundMode[]).filter((candidateMode) =>
    models.some((item) => modeForModel(item) === candidateMode),
  );

  function renderBillingNote() {
    return (
      <aside className="playground-billing-note" aria-label={t('计费提醒')} role="note">
        <CircleDollarSign aria-hidden="true" size={18} />
        <div>
          <strong>{t('本次测试会按正常 API 请求扣费')}</strong>
          <p>{t('请求会经过正式模型线路，并在使用日志中留下费用记录。')}</p>
        </div>
      </aside>
    );
  }

  function renderImageReferenceField() {
    if (editInput === null) {
      return (
        <div aria-disabled="true" className="zt-workbench__reference-field zt-workbench__reference-field--disabled">
          <div className="zt-workbench__reference-heading">
            <div>
              <span className="zt-workbench__reference-label">参考图</span>
              <p>当前模型仅支持文本生成图片，请切换到支持图像编辑的模型。</p>
            </div>
            <CircleAlert aria-hidden="true" size={17} />
          </div>
          <div className="zt-workbench__reference-disabled-state">
            <Images aria-hidden="true" size={18} />
            <strong>参考图编辑未开放</strong>
          </div>
        </div>
      );
    }
    const referenceBytes = referenceImages.reduce((total, reference) => total + reference.file.size, 0);
    const full = referenceImages.length >= editInput.max_files || referenceReading || imageBatchBusy;
    const formats = referenceFormats(editInput.mime_types);
    return (
      <div className="zt-workbench__reference-field" onDragOver={(event) => event.preventDefault()} onDrop={handleReferenceDrop}>
        <div className="zt-workbench__reference-heading">
          <div>
            <label htmlFor="workbench-image-references">参考图</label>
            <p>最多 {editInput.max_files} 张，单张不超过 {formatBytes(editInput.max_bytes)}，总大小不超过 {formatBytes(editInput.max_total_bytes)}。</p>
            <span className="zt-workbench__reference-summary">已选 {referenceImages.length} / {editInput.max_files} 张 · {formatBytes(referenceBytes)} / {formatBytes(editInput.max_total_bytes)}</span>
          </div>
          <button className="console-button console-button--secondary" disabled={full} type="button" onClick={() => referenceInput.current?.click()}>
            <Plus aria-hidden="true" size={15} />添加参考图
          </button>
        </div>
        <input
          ref={referenceInput}
          id="workbench-image-references"
          aria-label="上传参考图"
          accept={editInput.mime_types.join(',')}
          hidden
          disabled={referenceReading || imageBatchBusy}
          multiple={editInput.max_files > 1}
          type="file"
          onChange={handleReferenceImages}
        />
        {referenceImages.length === 0 ? (
          <button className="zt-workbench__reference-dropzone" disabled={full} type="button" onClick={() => referenceInput.current?.click()}>
            <Images aria-hidden="true" size={20} />
            <span>拖入参考图，或点击上传</span>
            <small>支持 {formats}{partialSale ? '，最多 4194304 像素' : nativeModel ? '，可粘贴，宽高均不超过 4096 像素' : ''}</small>
          </button>
        ) : (
          <div className={nativeModel ? 'zt-workbench__reference-list zt-image-reference-grid' : 'zt-workbench__reference-list'} aria-label="已选参考图">
            {referenceImages.map((reference, index) => (
              <div className="zt-workbench__reference-item" key={`${reference.file.name}-${reference.file.lastModified}-${index}`}>
                {reference.previewUrl === '' ? <Images aria-hidden="true" size={24} /> : <img alt={`参考图 ${index + 1}`} src={reference.previewUrl} />}
                <div><strong>{reference.file.name}</strong><span>{formatBytes(reference.file.size)}</span></div>
                <button aria-label={`删除参考图 ${index + 1}`} className="zt-workbench__reference-remove" disabled={imageBatchBusy} type="button" onClick={() => removeReferenceImage(index)}>移除</button>
              </div>
            ))}
            <button className="zt-workbench__reference-add" disabled={full} type="button" onClick={() => referenceInput.current?.click()}>
              <Plus aria-hidden="true" size={16} />继续添加参考图
            </button>
          </div>
        )}
        {referenceReading && <p className="console-field__help" role="status">正在校验参考图…</p>}
        {referenceError !== '' && <p className="zt-workbench__reference-error" role="alert">{referenceError}</p>}
      </div>
    );
  }

  function renderCatalogState() {
    if (catalogStatus === 'loading') return <div className="console-state">{t('正在加载可测试模型...')}</div>;
    if (catalogStatus === 'error') return <div className="console-alert" role="alert">{t('可测试模型加载失败，请刷新后重试。')}</div>;
    if (models.length === 0) return <div className="console-state">{t('当前账号暂无可在线测试的模型。')}</div>;
    if (modeModels.length === 0) return <div className="console-state">{t('当前能力暂无可用模型。')}</div>;
    if (selectedCatalog === null) return <div className="console-alert" role="alert">所选模型不支持当前工作台或已不可用。</div>;
    return null;
  }

  function renderKeyState() {
    const labels = {
      loading: '正在检查 Key...', error: 'Key 状态检查失败，暂不能提交。',
      available: '可用 Key（后端自动选择）', none: '没有可用 Key，请先创建。',
      expired: 'Key 已过期，请前往 Keys 管理。', disabled: 'Key 已停用，请前往 Keys 管理。',
      exhausted: 'Key 额度已用尽，暂不能提交。', unavailable: '没有可用 Key，存在多种限制或未知状态。',
    };
    return <div className="zt-workbench__key-footer" role="status" aria-label="Key 状态" aria-live="polite">
      <span>{labels[keys.status]}</span>
      <Link to="/console/keys">管理 Keys</Link>
      <button className="zt-workbench__icon-button" aria-label="刷新 Key 状态" title="刷新 Key 状态" disabled={keys.status === 'loading'} type="button" onClick={() => { void keys.refresh(); }}><RefreshCw aria-hidden="true" size={15} /></button>
    </div>;
  }

  function renderModelOptions() {
    return <>{model !== '' && selectedCatalog === null && <option value={model}>{model}（不可用）</option>}{modeModels.map((item) => (
      <option key={item.model_name} value={item.model_name}>
        {item.model_name}{mode === 'text' && item.supports_vision === true ? ` · ${t('视觉理解')}` : ''}
      </option>
    ))}</>;
  }

  function renderVisionPicker() {
    if (!canAttachImages) return null;
    return <>
      <button aria-label={t('添加图片附件')} title={t('添加图片附件')} type="button"
        className={workbench ? 'zt-workbench__icon-button' : 'console-button console-button--secondary playground-vision__picker'}
        disabled={requestStatus === 'sending' || vision.reading || vision.attachments.length >= PLAYGROUND_VISION_MAX_IMAGES}
        onClick={() => visionInput.current?.click()}>
        <ImagePlus aria-hidden="true" size={17} />
        {!workbench && t('添加图片附件')}
      </button>
      <input ref={visionInput} aria-label={t('上传图片附件')} accept={PLAYGROUND_VISION_MIME_TYPES.join(',')}
        hidden multiple type="file" onChange={handleVisionFiles} />
    </>;
  }

  function renderVisionAttachments() {
    return <>
      {canAttachImages && vision.attachments.length > 0 && (
        <ul className="playground-vision__list" aria-label={t('已选图片附件')}>
          {vision.attachments.map((image, index) => (
            <li key={image.id}>
              <img src={image.dataUrl} alt={t('图片附件 {{index}}', { index: index + 1 })} />
              <span title={image.name}>{image.name}</span>
              <button type="button" className="zt-workbench__icon-button"
                aria-label={t('移除图片附件 {{index}}', { index: index + 1 })} title={t('移除图片附件 {{index}}', { index: index + 1 })}
                disabled={requestStatus === 'sending' || vision.reading}
                onClick={() => vision.remove(image.id)}>
                <X aria-hidden="true" size={15} />
              </button>
            </li>
          ))}
        </ul>
      )}
      {vision.reading && <p className="console-field__help" role="status">{t('正在读取图片...')}</p>}
      {vision.error !== '' && <div className="console-alert playground-result-alert" role="alert">{t(vision.error)}</div>}
    </>;
  }

  function renderTextWorkbench() {
    return (
      <div className="zt-workbench zt-workbench--text" onPointerLeave={handleWorkbenchPointerLeave} onPointerMove={handleWorkbenchPointerMove}>
        <div aria-hidden="true" className="zt-workbench__pointer-follow" />
        <aside className="zt-workbench__conversation-rail" aria-label="文本会话" style={{ minWidth: 0 }}>
          <button className="zt-workbench__new-chat" type="button" onClick={startTextConversation}>
            <Plus aria-hidden="true" size={16} />
            <span>新对话</span>
          </button>
          <div className="zt-workbench__conversation-list">
            {visibleTextConversations.map((conversation) => (
              <button
                className={conversation.id === activeTextConversationID ? 'zt-workbench__conversation is-active' : 'zt-workbench__conversation'}
                key={conversation.id}
                type="button"
                onClick={() => openTextConversation(conversation.id)}
              >
                <MessageCircle aria-hidden="true" size={16} />
                <span>{conversation.title}</span>
              </button>
            ))}
          </div>
        </aside>
        <main className="zt-workbench__chat">
          {renderCatalogState()}
          <div className="zt-workbench__chat-scroll">
            {activeTextConversation === null ? (
              <div className="zt-workbench__empty">
                <div className="zt-workbench__empty-mark"><Sparkles aria-hidden="true" size={22} /></div>
                <h2>开始一段对话</h2>
                <p>选择模型，输入问题，直接体验当前账号的真实 API 能力。</p>
              </div>
            ) : (
              <div className="zt-workbench__thread" style={{ overflowWrap: 'anywhere' }}>
                {activeTextConversation.messages.map((message, index) => (
                  <div className={`zt-workbench__message zt-workbench__message--${message.role}`} key={`${activeTextConversation.id}-${index}`}>
                    <span>{message.role === 'user' ? '你' : 'ZTAPI'}</span>
                    <TextMessageContent content={message.content} assistant={message.role === 'assistant'} />
                  </div>
                ))}
              </div>
            )}
          </div>
          <form className="zt-workbench__composer" onSubmit={handleSubmit}>
            <div className="zt-workbench__composer-title">询问 ZTAPI</div>
            <textarea aria-label="输入消息" id="workbench-text-prompt" value={prompt} wrap={prompt.length > LONG_TEXT_INLINE_LENGTH ? 'off' : 'soft'} onChange={(event) => setPrompt(event.target.value)} onPaste={handleVisionPaste} />
            {renderVisionAttachments()}
            <div className="zt-workbench__composer-toolbar">
              <div className="zt-workbench__composer-left">
                <button aria-label="添加附件" className="zt-workbench__icon-button" title="添加文本附件" type="button" onClick={() => textAttachmentInput.current?.click()}>
                  <Paperclip aria-hidden="true" size={17} />
                </button>
                <input ref={textAttachmentInput} accept=".txt,.md,.json,.csv" hidden type="file" onChange={handleTextAttachment} />
                {renderVisionPicker()}
                <label className="zt-workbench__select-wrap" htmlFor="workbench-text-model">
                  <span className="sr-only">文本模型</span>
                  <select id="workbench-text-model" aria-label="文本模型" value={model} onChange={(event) => handleModelChange(event.target.value)}>
                    {renderModelOptions()}
                  </select>
                </label>
                {textAttachmentName !== '' && <span className="zt-workbench__attachment" title={textAttachmentName}><FilePlus2 aria-hidden="true" size={14} />{textAttachmentName}</span>}
              </div>
              <button className="zt-workbench__send" disabled={requestStatus === 'sending' || vision.reading || !canRun || prompt.trim() === '' || !textHistoryIsCurrent} type="submit">
                {requestStatus === 'sending' ? <RefreshCw aria-hidden="true" className="playground-status__spin" size={16} /> : <Send aria-hidden="true" size={16} />}
                <span>{requestStatus === 'sending' ? '发送中' : '发送'}</span>
              </button>
            </div>
            {textAttachmentError !== '' && <div className="console-alert playground-result-alert" role="alert">{t(textAttachmentError)}</div>}
            {renderKeyState()}
            {textHistoryWarning !== '' && <p className="zt-workbench__composer-meta" role="status" aria-label="聊天记录保存状态" aria-live="polite">{textHistoryWarning}</p>}
          </form>
          {requestStatus === 'error' && <div className="console-alert playground-result-alert" role="alert">{t(errorMessage)}</div>}
        </main>
      </div>
    );
  }

  function renderImageRenderControls(idPrefix: 'workbench' | 'playground') {
    if (nativeTiers) {
      const selectedSize = selectedImageRenderOption?.size ?? '';
      const optionsForSize = imageRenderOptions.filter((option) => option.size === selectedSize);
      return <>
        <div className="console-field">
          <label htmlFor={`${idPrefix}-image-scenario`}>图片比例</label>
          <select id={`${idPrefix}-image-scenario`} value={scenario?.ratio ?? ''} onChange={(event) => {
            const next = scenarios.find((item) => item.ratio === event.target.value);
            if (!next) return;
            const preferredQuality = scenario?.ratio === '1:1' && next.ratio !== '1:1' ? 'high' : requestImageQuality;
            const options = imageRenderOptions.filter((option) => option.size === next.size);
            setImageRatio(next.ratio);
            setImageRenderOption(options.find((option) => option.quality === preferredQuality) ??
              options.find((option) => option.quality === requestImageQuality) ?? defaultYunxinNativeImageRenderOption(options));
          }}>
            {scenarios.map((item) => <option key={item.ratio} value={item.ratio}>{t(item.label)}</option>)}
          </select>
          <p className="console-field__help">{t('实返像素可能与请求尺寸不同。')}</p>
        </div>
        <div className="console-field">
          <label htmlFor={`${idPrefix}-image-quality`}>{t('图片画质')}</label>
          <select id={`${idPrefix}-image-quality`} value={selectedImageRenderOption?.quality ?? ''}
            onChange={(event) => setImageRenderOption(optionsForSize.find((option) => option.quality === event.target.value))}>
            {optionsForSize.map((option) => <option key={option.quality} value={option.quality}>{t(imageQualityLabels[option.quality] ?? option.quality)}</option>)}
          </select>
          <p className="console-field__help">精绘（超清）通常更稳定，但不保证上游出图方向。场景比例仅按原像素居中裁切并保留原图，API 按实际用量计费。</p>
        </div>
      </>;
    }
    return (
      <>
        <div className="console-field">
          <label htmlFor={`${idPrefix}-image-aspect-ratio`}>图片比例</label>
          <select id={`${idPrefix}-image-aspect-ratio`} value={selectedImageRenderOption?.aspect_ratio ?? ''} onChange={(event) => handleImageAspectRatioChange(event.target.value)}>
            {imageAspectRatios.map((option) => <option key={option} value={option}>{option}</option>)}
          </select>
        </div>
        <div className="console-field">
          <label htmlFor={`${idPrefix}-image-resolution`}>图片分辨率</label>
          <select id={`${idPrefix}-image-resolution`} value={selectedImageRenderOption?.resolution ?? ''} onChange={(event) => handleImageResolutionChange(event.target.value)}>
            {imageResolutions.map((option) => <option key={option} value={option}>{option}</option>)}
          </select>
          {perImage && !partialSale && selectedImageRenderOption?.size && (
            <p className="console-field__help">{t('原生输出像素：{{size}}', { size: selectedImageRenderOption.size.replace('x', ' × ') })}</p>
          )}
        </div>
      </>
    );
  }

  function renderImageRequestControls(prefix: 'workbench' | 'playground') {
    const min = nativeBatch ? 1 : selectedOptions?.min_count ?? 1;
    const max = nativeBatch ? NATIVE_IMAGE_MAX_COUNT : selectedOptions?.max_count ?? 1;
    return (
      <div className="playground-option-grid">
        {renderImageRenderControls(prefix)}
        <div className="console-field">
          <label htmlFor={`${prefix}-image-count`}>图片数量</label>
          <select id={`${prefix}-image-count`} value={imageCount} onChange={(event) => setImageCount(Number(event.target.value))}>
            {Array.from({ length: Math.max(1, max - min + 1) }, (_, index) => min + index)
              .map((count) => <option key={count} value={count}>{count}</option>)}
          </select>
        </div>
        {!isEditingImage && !hideImageFormat && (
          <div className="console-field">
            <label htmlFor={`${prefix}-image-format`}>{prefix === 'workbench' ? '返回格式' : '图片格式'}</label>
            <select id={`${prefix}-image-format`} value={imageResponseFormat} onChange={(event) => setImageResponseFormat(event.target.value)}>
              {selectedOptions?.response_formats?.map((option) => <option key={option} value={option}>{option}</option>)}
            </select>
          </div>
        )}
      </div>
    );
  }

  function renderImageGallery(entries: ImageHistoryEntry[], inWorkbench: boolean) {
    return <div className={inWorkbench ? 'zt-workbench__gallery' : 'playground-media-gallery'}>
      {entries.flatMap(({ result, sequence, index, scenario: displayedScenario }) => result.images.map((image, offset) => {
        const source = imageSource(image);
        return source === '' ? null : <ImageWorkbenchResult key={`${sequence}-${index}-${offset}`} source={source}
          scenario={displayedScenario} number={index + offset + 1} caption={image.revised_prompt} workbench={inWorkbench} />;
      }))}
    </div>;
  }

  function renderImageWorkbench() {
    const galleryCount = imageHistory.reduce((total, { result }) => total + result.images.length, 0);
    const isEditing = referenceImages.length > 0;
    return (
      <div className="zt-workbench zt-workbench--media" onPointerLeave={handleWorkbenchPointerLeave} onPointerMove={handleWorkbenchPointerMove}>
        <div aria-hidden="true" className="zt-workbench__pointer-follow" />
        <section className="zt-workbench__config" aria-labelledby="image-config-heading">
          <div className="zt-workbench__section-heading"><div><p className="console-eyebrow">{isEditing ? '图像编辑' : '图像生成'}</p><h2 id="image-config-heading">{isEditing ? '编辑一张图片' : '创建一张图片'}</h2></div><Settings2 aria-hidden="true" size={18} /></div>
          {renderBillingNote()}
          {renderKeyState()}
          {renderCatalogState()}
          {catalogStatus === 'ready' && modeModels.length > 0 && <form className="zt-workbench__media-form" onSubmit={handleSubmit} onPaste={handleReferencePaste}>
            <div className="console-field"><label htmlFor="workbench-image-model">图片模型</label><select id="workbench-image-model" disabled={imageBatchBusy} value={model} onChange={(event) => handleModelChange(event.target.value)}>{renderModelOptions()}</select></div>
            <div className="zt-workbench__model-caption"><span>模型 ID</span><code>{model || '—'}</code></div>
            {renderImageReferenceField()}
            {partialSale && <p className="console-field__help">0.30 U / 张；每次 1 张。提示词 {estimateImagePromptTokens(prompt)} / 2000 本地估算 Token（非精确分词计数）。编辑限 1 张参考图、4194304 像素。其他规格及额外档位尚未开放，待验收。</p>}
            <div className="console-field"><label htmlFor="workbench-image-prompt">图片提示词</label><textarea id="workbench-image-prompt" maxLength={partialSale ? 8_000 : 4_000} rows={7} value={prompt} onChange={(event) => setPrompt(event.target.value)} /><p className="console-field__help">{prompt.length} / {partialSale ? 8000 : 4000} 字符</p></div>
            {renderImageRequestControls('workbench')}
            <div className="zt-workbench__action-row">
              <button aria-label="重置图像参数" className="zt-workbench__reset" title="重置图像参数" disabled={imageBatchBusy} type="button" onClick={resetImageForm}><RotateCcw aria-hidden="true" size={17} /></button>
              <button aria-label={isEditing ? '编辑图片' : '生成图片'} className="zt-workbench__run" disabled={requestStatus === 'sending' || imageBlocked || !canRun || prompt.trim() === ''} type="submit"><Play aria-hidden="true" size={15} /><span>RUN</span><small>{requestStatus === 'sending' ? '生成中...' : '按实际 API 计费'}</small></button>
            </div>
          </form>}
          {requestStatus === 'error' && <div className="console-alert playground-result-alert" role="alert">{t(errorMessage)}</div>}
        </section>
        <section className="zt-workbench__results" aria-labelledby="image-results-heading">
          <div className="zt-workbench__section-heading"><div><p className="console-eyebrow">输出记录</p><h2 id="image-results-heading">最近生成</h2></div><span className="zt-workbench__result-count">{galleryCount} 张图片</span></div>
          {imageBatch && <ImageBatchSummary batch={imageBatch} onStop={stopImageBatch} />}
          {galleryCount === 0 ? <div className="zt-workbench__media-empty"><Images aria-hidden="true" size={28} /><strong>暂无生成记录</strong><p>生成完成后，图片会显示在这里。</p></div> : renderImageGallery(imageHistory, true)}
          {imageResult !== null && <ResultRequest requestID={imageResult.request_id} t={t} />}
        </section>
      </div>
    );
  }

  function renderVideoOutput() {
    if (videoTask === null) return null;
    return <div className="zt-workbench__video-output">
      <div className={`playground-status playground-status--${videoTask.status}`} role="status">
        {video.query === 'loading' ? <RefreshCw aria-hidden="true" className="playground-status__spin" size={18} /> : videoTask.status === 'failed' ? <CircleAlert aria-hidden="true" size={18} /> : <VideoIcon aria-hidden="true" size={18} />}
        <div><strong>{videoStatusLabel(videoTask.status)}</strong>{videoTask.progress && <p>{videoTask.progress}</p>}</div>
      </div>
      {video.query === 'loading' && <p role="status">正在查询视频任务状态...</p>}
      {video.query === 'error' && <p className="console-alert" role="alert">视频状态查询失败，任务未重新提交。</p>}
      {video.query === 'paused' && videoTask.status !== 'unknown' && <p role="status">已暂停自动查询，请手动查询状态。</p>}
      {!keys.canQuery && keys.status !== 'loading' && <p role="status">当前没有可用于续查的 Key，请前往 Keys 管理。</p>}
      {videoTask.status === 'succeeded' && (videoTask.url ? <><video aria-label="生成的视频" controls src={videoTask.url} /><a className="console-button console-button--secondary" download href={videoTask.url} rel="noreferrer" target="_blank"><Download aria-hidden="true" size={15} />下载视频</a></> : <p role="status">任务已完成，暂未返回可用视频链接。</p>)}
      <div className="console-actions">
        <button className="console-button console-button--secondary" disabled={!keys.canQuery || video.query === 'loading'} type="button" onClick={video.retry}><RefreshCw aria-hidden="true" size={15} />重试查询状态</button>
        <button className="console-button console-button--secondary" title="仅移除此浏览器记录，不会取消任务或退款" type="button" onClick={video.dismiss}><RotateCcw aria-hidden="true" size={15} />移除本地任务</button>
      </div>
      <dl className="playground-metrics"><div><dt>任务 ID</dt><dd>{videoTask.task_id}</dd></div><div><dt>任务模型</dt><dd>{video.reference?.model}</dd></div><div><dt>本次费用</dt><dd>{billedAmount === null ? '请在使用日志中查看' : `${billedAmount.toFixed(6)} U`}</dd></div><div><dt>页面耗时</dt><dd>{elapsedMs === null ? '—' : `${elapsedMs} ms`}</dd></div><div><dt>上次确认状态</dt><dd>{videoTask.status}</dd></div></dl>
      <ResultRequest requestID={videoTask.request_id} t={t} />
    </div>;
  }

  function renderVideoWorkbench() {
    const hasVideoInput = selectedOptions?.supports_video_input === true;
    return (
      <div className="zt-workbench zt-workbench--media" onPointerLeave={handleWorkbenchPointerLeave} onPointerMove={handleWorkbenchPointerMove}>
        <div aria-hidden="true" className="zt-workbench__pointer-follow" />
        <section className="zt-workbench__config" aria-labelledby="video-config-heading">
          <div className="zt-workbench__section-heading"><div><p className="console-eyebrow">视频生成</p><h2 id="video-config-heading">创建一段视频</h2></div><Settings2 aria-hidden="true" size={18} /></div>
          {renderBillingNote()}
          {renderKeyState()}
          {video.warning !== '' && <p role="status" aria-live="polite">{video.warning}</p>}
          {renderCatalogState()}
          {catalogStatus === 'ready' && modeModels.length > 0 && <form className="zt-workbench__media-form" onSubmit={handleSubmit}>
            <div className="console-field"><label htmlFor="workbench-video-model">视频模型</label><select id="workbench-video-model" value={model} onChange={(event) => handleModelChange(event.target.value)}>{renderModelOptions()}</select></div>
            <div className="zt-workbench__model-caption"><span>模型 ID</span><code>{model || '—'}</code></div>
            <fieldset className="zt-workbench__mode-field"><legend>生成模式</legend><div className="zt-workbench__segmented is-single"><button aria-pressed="true" className="is-active" type="button">文生视频</button></div><p>{hasVideoInput ? '当前工作台仅支持文生视频，参考视频输入暂未接入。' : '根据提示词创建视频'}</p></fieldset>
            <div className="console-field"><label htmlFor="workbench-video-prompt">视频提示词</label><textarea id="workbench-video-prompt" maxLength={4_000} rows={6} value={prompt} onChange={(event) => setPrompt(event.target.value)} /><p className="console-field__help">{prompt.length} / 4000 字符</p></div>
            <div className="zt-workbench__range-field"><div><label htmlFor="workbench-video-duration">视频时长</label><output>{videoDuration} 秒</output></div><input id="workbench-video-duration" max={Math.max(...(selectedOptions?.duration_seconds ?? [20]))} min={Math.min(...(selectedOptions?.duration_seconds ?? [5]))} step="1" type="range" value={videoDuration} onChange={(event) => { const value = Number(event.target.value); const durations = selectedOptions?.duration_seconds ?? [value]; const nearest = durations.reduce((best, current) => Math.abs(current - value) < Math.abs(best - value) ? current : best, durations[0]); setVideoDuration(nearest); }} /><p>可选时长由当前模型目录提供。</p></div>
            <div className="playground-option-grid"><div className="console-field"><label htmlFor="workbench-video-size">分辨率</label><select id="workbench-video-size" value={videoSize} onChange={(event) => setVideoSize(event.target.value)}>{selectedOptions?.resolutions?.map((option) => <option key={option} value={option}>{option}</option>)}</select></div><div className="console-field"><label>能力</label><div className="zt-workbench__capability">文生视频</div></div></div>
            <button className="zt-workbench__run" disabled={requestStatus === 'sending' || !canRun || prompt.trim() === ''} type="submit"><Play aria-hidden="true" size={16} />{requestStatus === 'sending' ? '处理中...' : '生成视频'}</button>
          </form>}
          {requestStatus === 'error' && <div className="console-alert playground-result-alert" role="alert">{t(errorMessage)} <Link to="/console/logs">查看使用日志</Link></div>}
        </section>
        <section className="zt-workbench__results" aria-labelledby="video-results-heading">
          <div className="zt-workbench__section-heading"><div><p className="console-eyebrow">任务输出</p><h2 id="video-results-heading">生成结果</h2></div>{videoTask !== null && <span className="zt-workbench__result-count">{videoTask.status}</span>}</div>
          {videoTask === null ? <div className="zt-workbench__media-empty"><VideoIcon aria-hidden="true" size={28} /><strong>暂无生成记录</strong><p>提交任务后，状态和视频会显示在这里。</p></div> : renderVideoOutput()}
        </section>
      </div>
    );
  }

  if (workbench) {
    const title = mode === 'text' ? '文本工作台' : mode === 'image' ? '图像工作台' : '视频工作台';
    return (
      <div aria-label={t(title)} className={`console-page playground-page workbench-page workbench-page--${mode}`}>
        <h1 className="sr-only">{t(title)}</h1>
        {mode === 'text' ? renderTextWorkbench() : mode === 'image' ? renderImageWorkbench() : renderVideoWorkbench()}
        <section className="console-section workbench-code-section" aria-labelledby="playground-code-heading">
          <div className="console-section__heading"><div><p className="console-eyebrow">{t('接入代码')}</p><h2 id="playground-code-heading">{t('把相同模型接入你的程序')}</h2></div><button className="console-icon-action" type="button" disabled={example === ''} onClick={copyExample}>{copyState === 'success' ? <Check aria-hidden size={15} /> : <Copy aria-hidden size={15} />}{t('复制代码')}</button></div>
          <pre className="playground-code" data-testid="playground-code"><code>{example || '当前所选模型没有可用的工作台接入示例。'}</code></pre>
          <p className="playground-copy-status" aria-live="polite" role="status">{copyState === 'success' && t('已复制')}{copyState === 'error' && t('复制失败，请手动复制')}</p>
        </section>
      </div>
    );
  }

  return (
    <div className={`console-page playground-page${workbench ? ' workbench-page' : ''}`}>
      <header className="console-page__header">
        <div>
          <p className="console-eyebrow">{workbench ? t('工作台') : t('接入验证')}</p>
          <h1>{workbench ? t(mode === 'text' ? '文本工作台' : mode === 'image' ? '图像工作台' : '视频工作台') : t('在线 API 测试')}</h1>
        </div>
        <p>{workbench ? t('使用当前账号的 API Key，直接体验真实模型能力。') : t('用当前账号真实调用模型，确认模型、余额、计费和返回结果是否正常。')}</p>
      </header>

      <div className="playground-grid">
        <section className="console-panel" aria-labelledby="playground-request-heading">
          <div className="console-panel__heading">
            <Play aria-hidden="true" size={19} />
            <h2 id="playground-request-heading">{t('发送测试请求')}</h2>
          </div>

          <aside className="playground-billing-note" aria-label={t('计费提醒')} role="note">
            <CircleDollarSign aria-hidden="true" size={18} />
            <div>
              <strong>{t('本次测试会按正常 API 请求扣费')}</strong>
              <p>{t('请求会经过正式模型线路，并在使用日志中留下费用记录。')}</p>
            </div>
          </aside>

          {renderKeyState()}
          {mode === 'video' && video.warning !== '' && <p role="status" aria-live="polite">{video.warning}</p>}
          {catalogStatus === 'loading' && <div className="console-state">{t('正在加载可测试模型...')}</div>}
          {catalogStatus === 'error' && <div className="console-alert" role="alert">{t('可测试模型加载失败，请刷新后重试。')}</div>}
          {catalogStatus === 'ready' && models.length === 0 && <div className="console-state">{t('当前账号暂无可在线测试的模型。')}</div>}
          {catalogStatus === 'ready' && models.length > 0 && (
            <>
              {!workbench && <div className="playground-mode-tabs" aria-label={t('工作台能力')}>
                {availableModes.map((candidateMode) => {
                  const label = candidateMode === 'text' ? '文本' : candidateMode === 'image' ? '图片' : '视频';
                  return (
                    <button aria-pressed={candidateMode === mode} className={candidateMode === mode ? 'playground-mode-tab is-active' : 'playground-mode-tab'} key={candidateMode} type="button" onClick={() => handleModeChange(candidateMode)}>
                      {candidateMode === 'image' ? <ImageIcon aria-hidden="true" size={16} /> : candidateMode === 'video' ? <VideoIcon aria-hidden="true" size={16} /> : null}
                      {label}
                    </button>
                  );
                })}
              </div>}
              {modeModels.length === 0 ? <div className="console-state">{t('当前能力暂无可用模型。')}</div> : (
                <form className="playground-form" onSubmit={handleSubmit} onPaste={mode === 'image' ? handleReferencePaste : undefined}>
                  <div className="console-field">
                    <label htmlFor={mode === 'text' ? 'playground-model' : `playground-${mode}-model`}>{mode === 'text' ? t('测试模型') : `${mode === 'image' ? '图片' : '视频'}模型`}</label>
                    <select id={mode === 'text' ? 'playground-model' : `playground-${mode}-model`} disabled={mode === 'image' && imageBatchBusy} value={model} onChange={(event) => handleModelChange(event.target.value)}>
                      {renderModelOptions()}
                    </select>
                  </div>
                  <div className="console-field">
                    <label htmlFor={mode === 'text' ? 'playground-prompt' : `playground-${mode}-prompt`}>{mode === 'text' ? t('测试问题') : `${mode === 'image' ? '图片' : '视频'}提示词`}</label>
                    <textarea id={mode === 'text' ? 'playground-prompt' : `playground-${mode}-prompt`} maxLength={mode === 'text' ? undefined : partialSale ? 8_000 : 4_000} rows={mode === 'text' ? 7 : 5} value={prompt} wrap={mode === 'text' ? prompt.length > LONG_TEXT_INLINE_LENGTH ? 'off' : 'soft' : undefined} onChange={(event) => setPrompt(event.target.value)} onPaste={mode === 'text' ? handleVisionPaste : undefined} />
                    {mode === 'text' && <>{renderVisionAttachments()}{renderVisionPicker()}</>}
                    {mode !== 'text' && <p className="console-field__help">{t('{{count}} / 4000 字符', { count: prompt.length })}</p>}
                  </div>
                  {mode === 'image' && renderImageReferenceField()}
                  {mode === 'image' && selectedOptions && renderImageRequestControls('playground')}
                  {mode === 'video' && selectedOptions && (
                    <div className="playground-option-grid">
                      <div className="console-field"><label htmlFor="playground-video-size">视频分辨率</label><select id="playground-video-size" value={videoSize} onChange={(event) => setVideoSize(event.target.value)}>{selectedOptions.resolutions?.map((option) => <option key={option} value={option}>{option}</option>)}</select></div>
                      <div className="console-field"><label htmlFor="playground-video-duration">视频时长</label><select id="playground-video-duration" value={videoDuration} onChange={(event) => setVideoDuration(Number(event.target.value))}>{selectedOptions.duration_seconds?.map((duration) => <option key={duration} value={duration}>{duration} 秒</option>)}</select></div>
                    </div>
                  )}
                  <button className="console-button console-button--primary" disabled={requestStatus === 'sending' || (mode === 'text' && vision.reading) || (mode === 'image' && imageBlocked) || !canRun || prompt.trim() === ''} type="submit">
                    <Play aria-hidden="true" size={16} />
                    {requestStatus === 'sending' ? (mode === 'video' ? '正在等待任务...' : t('正在调用...')) : mode === 'image' ? (isEditingImage ? '编辑图片' : '生成图片') : mode === 'video' ? '生成视频' : t('发送测试请求')}
                  </button>
                </form>
              )}
            </>
          )}
          {requestStatus === 'error' && <div className="console-alert playground-result-alert" role="alert">{t(errorMessage)}</div>}
        </section>

        <section className="console-panel playground-result" aria-labelledby="playground-result-heading">
          <div className="console-panel__heading">
            {requestStatus === 'error' ? <CircleAlert aria-hidden="true" size={19} /> : <CheckCircle2 aria-hidden="true" size={19} />}
            <h2 id="playground-result-heading">{t('调用结果')}</h2>
          </div>
          {mode === 'text' && chatResult !== null ? (
            <div className="playground-result__body">
              <div className="playground-answer">{chatResult.text}</div>
              <dl className="playground-metrics"><div><dt>{t('Token 用量')}</dt><dd>{chatResult.usage?.total_tokens ?? 0} tokens</dd></div><div><dt>{t('本次费用')}</dt><dd>{billedAmount === null ? t('入账中') : `${billedAmount.toFixed(6)} U`}</dd></div><div><dt>{t('页面耗时')}</dt><dd>{elapsedMs === null ? '—' : `${elapsedMs} ms`}</dd></div><div><dt>{t('结束原因')}</dt><dd>{chatResult.finish_reason || '—'}</dd></div></dl>
              <ResultRequest requestID={chatResult.request_id} t={t} />
            </div>
          ) : mode === 'image' && imageBatch !== null ? (
            <div className="playground-result__body">
              <ImageBatchSummary batch={imageBatch} onStop={stopImageBatch} />
              {renderImageGallery(imageHistory.filter((item) => item.sequence === imageBatch.sequence), false)}
              {imageResult !== null && <ResultRequest requestID={imageResult.request_id} t={t} />}
            </div>
          ) : mode === 'image' && imageResult !== null ? (
            <div className="playground-result__body">
              <div className="playground-media-gallery">{imageResult.images.map((image, index) => { const source = imageSource(image); return source === '' ? null : <figure className="playground-media-card" key={`${source}-${index}`}><img alt={`生成结果 ${index + 1}`} src={source} /><figcaption><span>{image.revised_prompt || '生成结果'}</span><a download={imageDownloadName(source, `image-${index + 1}`)} href={source} rel="noreferrer" target="_blank"><Download aria-hidden="true" size={14} />下载图片 {index + 1}</a></figcaption></figure>; })}</div>
              <dl className="playground-metrics"><div><dt>{t('图片数量')}</dt><dd>{imageResult.images.length}</dd></div><div><dt>{t('本次费用')}</dt><dd>{billedAmount === null ? t('入账中') : `${billedAmount.toFixed(6)} U`}</dd></div><div><dt>{t('页面耗时')}</dt><dd>{elapsedMs === null ? '—' : `${elapsedMs} ms`}</dd></div><div><dt>{t('请求状态')}</dt><dd>{t('已完成')}</dd></div></dl>
              <ResultRequest requestID={imageResult.request_id} t={t} />
            </div>
          ) : mode === 'video' && videoTask !== null ? (
            renderVideoOutput()
          ) : <div className="console-state">{t('发送请求后，模型回答和本次费用会显示在这里。')}</div>}
        </section>
      </div>

      <section className="console-section" aria-labelledby="playground-code-heading">
        <div className="console-section__heading"><div><p className="console-eyebrow">{t('接入代码')}</p><h2 id="playground-code-heading">{t('把相同模型接入你的程序')}</h2></div><button className="console-icon-action" type="button" disabled={example === ''} onClick={copyExample}>{copyState === 'success' ? <Check aria-hidden size={15} /> : <Copy aria-hidden size={15} />}{t('复制代码')}</button></div>
        <pre className="playground-code" data-testid="playground-code"><code>{example || '当前所选模型没有可用的工作台接入示例。'}</code></pre>
        <p className="playground-copy-status" aria-live="polite" role="status">{copyState === 'success' && t('已复制')}{copyState === 'error' && t('复制失败，请手动复制')}</p>
      </section>
    </div>
  );
}

function ResultRequest({ requestID, t }: { requestID: string; t: (key: string, vars?: Record<string, string | number>) => string }) {
  return <div className="playground-request-id"><span>{t('请求 ID')}</span><code>{requestID || '—'}</code>{requestID !== '' && <Link className="console-button console-button--secondary" to={`/console/logs?request_id=${encodeURIComponent(requestID)}`}>{t('在使用日志中查看')}</Link>}</div>;
}
