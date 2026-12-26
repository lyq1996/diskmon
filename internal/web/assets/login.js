(function() {
    'use strict';

    const form = document.getElementById('login-form');
    const submitBtn = document.getElementById('login-submit');
    const pwdInput = document.getElementById('password');
    const toggleBtn = document.getElementById('toggle-password');

    if (toggleBtn && pwdInput) {
        toggleBtn.addEventListener('click', () => {
            const isHidden = pwdInput.type === 'password';
            pwdInput.type = isHidden ? 'text' : 'password';
            toggleBtn.textContent = isHidden ? 'Hide' : 'Show';
            toggleBtn.setAttribute('aria-pressed', isHidden ? 'true' : 'false');
        });
    }

    if (form && submitBtn) {
        form.addEventListener('submit', () => {
            submitBtn.disabled = true;
            submitBtn.textContent = 'Signing In...';
        });
        window.addEventListener('pageshow', () => {
            submitBtn.disabled = false;
            submitBtn.textContent = 'Sign In';
        });
    }
})();
