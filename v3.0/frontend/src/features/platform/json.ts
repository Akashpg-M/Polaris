export function parseObject(value: string) {
  const parsed: unknown = JSON.parse(value || '{}');
  if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object') throw new Error('Value must be a JSON object.');
  return parsed as Record<string, unknown>;
}
