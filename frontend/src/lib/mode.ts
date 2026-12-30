const OPERATOR_PATH = '/ops';

/** /ops is the operator's console, which acts for every client. Everywhere else a customer uses his own accounts. */
export const IS_OPERATOR = location.pathname === OPERATOR_PATH || location.pathname.startsWith(`${OPERATOR_PATH}/`);

/** Leaves the page for the broker's sign-in, which also opens new accounts. */
export const goToSignIn = (): void => location.assign(IS_OPERATOR ? `/login?to=ops` : '/login');
