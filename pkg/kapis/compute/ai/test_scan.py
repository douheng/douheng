import json
import tempfile
import unittest
from pathlib import Path

from scan import scan


class ModelScan(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        (self.root / 'config.json').write_text('{"model_type":"qwen"}')
        self.weights = self.root / 'weights.safetensors'

    def test_contents_and_metadata(self):
        self.weights.write_bytes(b'weights')
        report = scan(self.root)
        self.assertEqual(report['files'], 2)
        self.assertEqual(report['architecture'], 'qwen')
        self.assertEqual(scan(self.root), report)
        self.assertEqual(report['weightBytes'], len(b'weights'))
        self.assertFalse(report['chatTemplate'])
        (self.root / 'tokenizer_config.json').write_text('{"chat_template":"hello"}')
        self.assertTrue(scan(self.root)['chatTemplate'])
        self.weights.write_bytes(b'changed')
        self.assertNotEqual(scan(self.root)['digest'], report['digest'])

    def test_no_weights_or_missing_shard(self):
        with self.assertRaises(ValueError):
            scan(self.root)
        self.weights.write_bytes(b'weights')
        index = self.root / 'model.safetensors.index.json'
        for shard in ('missing.safetensors', '../config.json'):
            index.write_text(json.dumps({'weight_map': {'w': shard}}))
            with self.assertRaises(ValueError):
                scan(self.root)

    def test_text_config(self):
        self.weights.write_bytes(b'weights')
        (self.root / 'config.json').write_text(json.dumps({
            'text_config': {'num_attention_heads': 28, 'max_position_embeddings': 2048, 'dtype': 'bfloat16'},
            'quantization_config': {'quant_method': 'awq'}}))
        report = scan(self.root)
        self.assertEqual([report[k] for k in ('heads','maxContext','dtype','quantization')],
                         [28,2048,'bfloat16','awq'])

    def test_attention_metadata(self):
        self.weights.write_bytes(b'weights')
        text = dict(num_attention_heads=32, hidden_size=4096, num_key_value_heads=8,
                    num_hidden_layers=24)
        def shape():
            (self.root / 'config.json').write_text(json.dumps({'text_config': text}))
            report = scan(self.root)
            return report['kvHeads'], report['headDim'], report['layers']
        self.assertEqual(shape(), (8, 128, 24))
        text['head_dim'] = 96
        self.assertEqual(shape(), (8, 96, 24))
        text['kv_lora_rank'] = 512
        self.assertEqual(shape(), (0, 0, 0))
        del text['kv_lora_rank']
        text['num_key_value_heads'] = 7
        self.assertEqual(shape(), (0, 0, 0))
