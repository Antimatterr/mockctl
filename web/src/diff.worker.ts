import { diffMessages } from './diff';
import type { Message } from './types';

self.onmessage = (e: MessageEvent<{ id: number; a: Message | null; b: Message | null }>) => {
  const { id, a, b } = e.data;
  self.postMessage({ id, result: diffMessages(a, b) });
};
