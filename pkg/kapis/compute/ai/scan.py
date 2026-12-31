# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

import hashlib
import json
import pathlib


def scan(base):
    cfg = base / 'config.json'
    if cfg.is_symlink() or not cfg.is_file() or cfg.stat().st_size > 4194304:
        raise ValueError('invalid config')
    config = json.loads(cfg.read_bytes())
    if not isinstance(config, dict):
        raise ValueError('invalid config')
    text = config.get('text_config')
    text = text if isinstance(text, dict) else config
    quant = config.get('quantization_config') or text.get('quantization_config')
    def positive(key):
        n = text.get(key)
        return n if type(n) is int and 0 < n <= 2**31-1 else 0

    heads = positive('num_attention_heads')
    hidden = positive('hidden_size')
    dim = positive('head_dim')
    if 'head_dim' not in text and heads and hidden % heads == 0:
        dim = hidden // heads
    kv = positive('num_key_value_heads')
    layers = positive('num_hidden_layers')
    # Report only conventional attention geometry. Compressed or hybrid
    # caches need engine-specific estimates.
    if (not heads or not kv or heads % kv or not dim or not layers or
            any(key in text for key in ('kv_lora_rank', 'linear_num_key_heads',
                                        'layer_types', 'multi_query_group_num'))):
        kv = dim = layers = 0

    total = count = weight_bytes = 0
    weights = False
    digest = hashlib.sha256()
    for file in sorted(base.rglob('*')):
        if file.is_symlink():
            raise ValueError('symlink not supported')
        if file.is_dir():
            continue
        if not file.is_file():
            raise ValueError('not a regular file')
        with file.open('rb') as stream:
            part = hashlib.sha256()
            for chunk in iter(lambda: stream.read(8388608), b''):
                part.update(chunk)
                total += len(chunk)
        digest.update(file.relative_to(base).as_posix().encode()+b'\0'+part.digest())
        count += 1
        if file.parent == base and file.suffix == '.safetensors':
            weight_bytes += file.stat().st_size
        weights |= file.parent == base and file.suffix == '.safetensors' and file.stat().st_size > 0
    if not weights:
        raise ValueError('no safetensors weights')
    for index in base.glob('*.safetensors.index.json'):
        if index.stat().st_size > 16777216:
            raise ValueError('invalid index')
        shards = json.loads(index.read_bytes()).get('weight_map')
        if not isinstance(shards, dict) or not shards:
            raise ValueError('invalid index')
        for shard in set(shards.values()):
            if not shard.endswith('.safetensors') or pathlib.Path(shard).name != shard or not (base/shard).is_file() or not (base/shard).stat().st_size:
                raise ValueError('missing shard')
    tokenizer = base / 'tokenizer_config.json'
    template = any((base / name).is_file() for name in ('chat_template.json', 'chat_template.jinja'))
    if not template and tokenizer.is_file() and tokenizer.stat().st_size <= 4194304:
        try:
            template = bool(json.loads(tokenizer.read_bytes()).get('chat_template'))
        except (ValueError, AttributeError):
            pass
    return dict(weightBytes=weight_bytes, chatTemplate=template, digest=digest.hexdigest(), files=count, bytes=total,
                dtype=str(text.get('dtype') or text.get('torch_dtype') or config.get('torch_dtype') or '')[:32],
                quantization=str(quant.get('quant_method') or 'unknown')[:32] if isinstance(quant, dict) else '',
                maxContext=positive('max_position_embeddings'), heads=heads,
                kvHeads=kv, headDim=dim, layers=layers,
                architecture=str(config.get('model_type', 'unknown'))[:100])


if __name__ == '__main__':
    try:
        report = scan(pathlib.Path('/weights'))
    except (ValueError, AttributeError, TypeError, OSError) as err:
        code = str(err)
        if code not in ('invalid config', 'missing shard', 'no safetensors weights',
                        'invalid index', 'symlink not supported'):
            code = 'unreadable'
        pathlib.Path('/dev/termination-log').write_text(code)
        raise SystemExit(1)
    pathlib.Path('/dev/termination-log').write_text(json.dumps(report))
