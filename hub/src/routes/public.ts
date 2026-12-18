/** Routes that need no credentials: health, the API description, the favicon and the bot identity files. */
import { handleBotTransparencyRoutes } from '../bot-auth';
import { handleFaviconRoute } from '../favicon';
import { handleOpenApiRoute } from '../openapi';
import { getActiveAdapterPackHealthStatus } from '../pack-verify';
import { HUB_VERSION } from '../update-check';
import type { HubContext } from './context';

export async function handlePublicRoutes(c: HubContext): Promise<Response | null> {
  const { request, url, env } = c;

  if (request.method === 'GET' && url.pathname === '/health') {
    const packSt = getActiveAdapterPackHealthStatus(env);
    return Response.json({
      ok: true,
      packSeq: packSt.packSeq,
      ...(packSt.packExpired ? { packExpired: true } : {}),
    });
  }
  const openApiRes = handleOpenApiRoute(request, url, HUB_VERSION);
  if (openApiRes) return openApiRes;
  const faviconRes = handleFaviconRoute(request, url);
  if (faviconRes) return faviconRes;
  const botRes = await handleBotTransparencyRoutes(request, url, env, HUB_VERSION, c.resolveEffectiveBypassAllowlist);
  if (botRes) return botRes;

  return null;
}
