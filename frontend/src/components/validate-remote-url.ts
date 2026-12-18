/** 前端先挡一层明显错误，真正的校验仍以引擎返回为准。 */
export function validateRemoteUrl(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed) return '订阅地址不能为空'
  let parsed: URL
  try {
    parsed = new URL(trimmed)
  } catch {
    return '订阅地址不是合法 URL'
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    return '订阅地址只支持 http/https'
  }
  if (!parsed.hostname) return '订阅地址缺少主机'
  if (parsed.username || parsed.password) return '订阅地址不能包含内嵌凭据'
  return null
}
