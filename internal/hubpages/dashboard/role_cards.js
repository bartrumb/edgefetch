// The owner's cards, and what fills each. A card that this hub does not offer is not on the page.
const OWNER_CARDS = {
  'caller-keys-card': () => loadCallerKeysCard(),
  'node-tokens-card': () => loadNodeTokensCard(),
  'secrets-card': () => loadSecretsCard(),
  'robots-bypass-card': () => loadRobotsBypassCard(),
  'policy-card': () => loadPolicyCard(),
};
function loadPolicyCards(data) {
  if (policyCardsLoaded) return;
  policyCardsLoaded = true;
  const isOwner = Boolean(data && data.viewer && data.viewer.role === 'owner');
  for (const [id, load] of Object.entries(OWNER_CARDS)) {
    const card = el(id);
    if (!card) continue;
    card.style.display = isOwner ? 'block' : 'none';
    if (isOwner) load();
  }
  if (el('sharing-card')) loadSharingCard();
}
