const fs = require('fs');
const path = require('path');

const filePath = path.join(__dirname, '..', 'app', 'templates', 'debts.html');
let content = fs.readFileSync(filePath, 'utf8');

// 1. Replace the Export button with Add Debt button
const oldButton = `<button\r\n                class="px-4 py-2 bg-white border border-slate-200 text-slate-600 text-[9px] font-black uppercase tracking-widest rounded-xl hover:bg-slate-50 transition-all flex items-center gap-2 shadow-sm">\r\n                <i class="fas fa-download text-[8px]"></i> <span>Export</span>\r\n            </button>`;

const newButton = `<button onclick="openDebtModal()"\r\n                class="px-4 py-2 bg-gradient-to-br from-orange-500 to-amber-600 text-white text-[9px] font-black uppercase tracking-widest rounded-xl hover:opacity-90 active:scale-95 transition-all shadow-md flex items-center gap-2 whitespace-nowrap">\r\n                <i class="fas fa-plus text-[8px]"></i> <span>Add Debt</span>\r\n            </button>`;

content = content.replace(oldButton, newButton);

// 2. Replace the edit button (view/car link) with edit modal button
content = content.replace(
    `<a href="/cars?edit=${debt.car_id}" class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-indigo-600 hover:border-indigo-500 rounded-lg transition-all shadow-sm">\r\n                                    <i class="fas fa-eye text-[9px]"></i>\r\n                                </a>`,
    `<button onclick="editDebt('${debt.id}')" class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-indigo-600 hover:border-indigo-500 rounded-lg transition-all shadow-sm">\r\n                                    <i class="fas fa-edit text-[9px]"></i>\r\n                                </button>`
);

content = content.replace(
    `<button class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-rose-600 hover:border-rose-500 rounded-lg transition-all shadow-sm" title="Delete Debt Instance">`,
    `<button onclick="deleteDebt('${debt.id}')" class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-rose-600 hover:border-rose-500 rounded-lg transition-all shadow-sm"`
);

// 3. Replace the entire <script> section with new one including modal
const scriptStart = '<script>';
const scriptEnd = '</script>';
const oldScriptIdx = content.indexOf(scriptStart);
const afterScriptIdx = content.lastIndexOf(scriptEnd);

// Build the new content: before <script> + new script + after </script>
const beforeScript = content.substring(0, oldScriptIdx);
const afterScript = content.substring(afterScriptIdx + scriptEnd.length);

const newScript = `<script>
    let page = 1;
    let loading = false;
    let hasMore = true;
    let searchTerm = "";
    let isEditMode = false;
    let isDeleteMode = false;
    let currentDebtId = null;

    const tableBody = document.getElementById('debtsTableBody');
    const loadingIndicator = document.getElementById('loadingIndicator');
    const loadMoreTrigger = document.getElementById('loadMoreTrigger');
    const noDataMessage = document.getElementById('noDataMessage');
    const searchInput = document.getElementById('debtSearchInput');

    const modal = document.getElementById('debtModal');

    async function fetchDebts(reset = false) {
        if (loading || (!hasMore && !reset)) return;
        if (reset) { page = 1; hasMore = true; tableBody.innerHTML = ''; noDataMessage.classList.add('hidden'); }

        loading = true;
        if (page === 1) loadingIndicator.classList.remove('hidden');

        try {
            const response = await fetch(\`/api/debts?page=\${page}&search=\${encodeURIComponent(searchTerm)}\`);
            if (!response.ok) throw new Error('Ledger Access Failed');
            const data = await response.json();

            if (page === 1 && data.total !== undefined) {
                document.getElementById('stat-debtor-count').textContent = data.total;
                const totalPending = data.debts ? data.debts.reduce((sum, d) => sum + d.remaining_balance, 0) : 0;
                document.getElementById('stat-pending-amount').textContent = \`Ush \${totalPending.toLocaleString()}\`;
                const overdueCount = data.debts ? data.debts.filter(d => new Date(d.payment_deadline) < new Date()).length : 0;
                document.getElementById('stat-overdue-count').textContent = overdueCount;
            }

            if (data.debts && data.debts.length > 0) {
                data.debts.forEach(debt => {
                    const row = document.createElement('tr');
                    row.className = "group hover:bg-slate-50/80 transition-all duration-200 border-b border-slate-50 last:border-0";

                    const deadline = new Date(debt.payment_deadline);
                    const now = new Date();
                    const diffDays = Math.ceil((deadline - now) / (1000 * 60 * 60 * 24));
                    const statusClass = diffDays < 0 ? "bg-rose-50 text-rose-600 border-rose-100" : diffDays <= 7 ? "bg-amber-50 text-amber-600 border-amber-100" : "bg-emerald-50 text-emerald-600 border-emerald-100";
                    const statusText = diffDays < 0 ? \`\${Math.abs(diffDays)}d overdue\` : \`\${diffDays}d left\`;

                    row.innerHTML = \`
                        <td class="px-5 py-3">
                            <span class="text-[10px] font-black text-slate-900 tracking-tight uppercase">\${debt.car_number_plate || 'N/A'}</span>
                        </td>
                        <td class="px-5 py-3">
                            <div class="flex flex-col">
                                <span class="text-[10px] font-black text-slate-700 uppercase tracking-wide truncate w-64">\${debt.client_name || 'N/A'}</span>
                                <a href="tel:\${debt.client_phone}" class="text-[8px] font-bold text-indigo-500 hover:underline transition-colors">\${debt.client_phone || 'N/A'}</a>
                            </div>
                        </td>
                        <td class="px-5 py-3">
                            <span class="text-[10px] font-black text-rose-600 tracking-tight">Ush \${debt.remaining_balance.toLocaleString()}</span>
                        </td>
                        <td class="px-5 py-3">
                            <div class="flex items-center gap-2">
                                <span class="px-2 py-0.5 rounded text-[8px] font-black uppercase tracking-tight border \${statusClass}">\${statusText}</span>
                                <span class="text-[8px] font-black text-slate-300 uppercase tracking-widest">\${deadline.toLocaleDateString()}</span>
                            </div>
                        </td>
                        <td class="px-5 py-3 text-right">
                            <div class="flex justify-end gap-2 transition-all duration-300">
                                <button onclick="editDebt('\${debt.id}')" class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-indigo-600 hover:border-indigo-500 rounded-lg transition-all shadow-sm">
                                    <i class="fas fa-edit text-[9px]"></i>
                                </button>
                                <button onclick="deleteDebt('\${debt.id}')" class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-rose-600 hover:border-rose-500 rounded-lg transition-all shadow-sm">
                                    <i class="fas fa-trash text-[9px]"></i>
                                </button>
                            </div>
                        </td>
                    \`;
                    tableBody.appendChild(row);
                });
                page++;
                hasMore = data.has_more;
            } else if (page === 1) {
                noDataMessage.classList.remove('hidden');
                hasMore = false;
            } else {
                hasMore = false;
            }
        } catch (error) { console.error('Ledger Sync Critical Failure:', error); }
        finally { loading = false; loadingIndicator.classList.add('hidden'); }
    }

    // Modal Functions
    function openDebtModal() {
        isEditMode = false;
        isDeleteMode = false;
        currentDebtId = null;
        document.getElementById('debtForm').reset();
        document.getElementById('debtIdField').value = '';
        document.getElementById('deleteConfirmArea').classList.add('hidden');
        document.getElementById('debtModalTitle').textContent = 'New Debt Record';
        document.getElementById('debtModalSubtitle').textContent = 'Register a new receivable';
        document.getElementById('debtSubmitText').textContent = 'Create Debt';
        document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-plus';
        document.querySelectorAll('#debtForm input, #debtForm select, #debtForm textarea').forEach(el => el.disabled = false);
        document.getElementById('debtSubmitBtn').classList.remove('hidden');
        document.getElementById('debtSubmitBtn').style.display = '';

        modal.classList.remove('hidden');
        setTimeout(() => {
            modal.classList.add('opacity-100');
            modal.children[0].classList.remove('scale-95');
            modal.children[0].classList.add('scale-100');
        }, 10);
    }

    function closeDebtModal() {
        modal.classList.remove('opacity-100');
        modal.children[0].classList.remove('scale-100');
        modal.children[0].classList.add('scale-95');
        setTimeout(() => modal.classList.add('hidden'), 300);
    }

    async function editDebt(id) {
        try {
            const response = await fetch(\`/api/debts?search=&limit=50\`);
            if (!response.ok) throw new Error('Failed to fetch debts');
            const data = await response.json();
            const debt = data.debts.find(d => d.id === id);
            if (!debt) throw new Error('Debt not found');

            isEditMode = true;
            isDeleteMode = false;
            currentDebtId = id;

            document.getElementById('debtIdField').value = debt.id;
            document.getElementById('debtClientIdField').value = debt.client_id || '';
            document.getElementById('debtCarIdField').value = debt.car_id || '';
            document.getElementById('debtClientDisplay').value = debt.client_name || '';
            document.getElementById('debtCarDisplay').value = debt.car_number_plate || '';
            document.getElementById('debtBalanceField').value = debt.remaining_balance || 0;
            
            const deadline = new Date(debt.payment_deadline);
            document.getElementById('debtDeadlineField').value = deadline.toISOString().slice(0, 10);
            const nextPay = new Date(debt.next_payment_date);
            document.getElementById('debtNextPayField').value = nextPay.toISOString().slice(0, 10);
            document.getElementById('debtStatusField').value = debt.status || 'pending';

            document.getElementById('deleteConfirmArea').classList.add('hidden');
            document.getElementById('debtModalTitle').textContent = 'Edit Debt';
            document.getElementById('debtModalSubtitle').textContent = 'Modify receivable record';
            document.getElementById('debtSubmitText').textContent = 'Save Changes';
            document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-check';
            document.querySelectorAll('#debtForm input, #debtForm select, #debtForm textarea').forEach(el => el.disabled = false);
            document.getElementById('debtSubmitBtn').classList.remove('hidden');
            document.getElementById('debtSubmitBtn').style.display = '';

            modal.classList.remove('hidden');
            setTimeout(() => {
                modal.classList.add('opacity-100');
                modal.children[0].classList.remove('scale-95');
                modal.children[0].classList.add('scale-100');
            }, 10);
        } catch (err) {
            console.error(err);
            showToast('Failed to load debt data', 'error');
        }
    }

    function deleteDebt(id) {
        currentDebtId = id;
        isDeleteMode = true;
        
        fetch(\`/api/debts?search=&limit=50\`).then(r => r.json()).then(data => {
            const debt = data.debts.find(d => d.id === id);
            if (!debt) throw new Error('Not found');

            document.getElementById('debtIdField').value = debt.id;
            document.getElementById('debtClientIdField').value = debt.client_id || '';
            document.getElementById('debtCarIdField').value = debt.car_id || '';
            document.getElementById('debtClientDisplay').value = debt.client_name || '';
            document.getElementById('debtCarDisplay').value = debt.car_number_plate || '';
            document.getElementById('debtBalanceField').value = debt.remaining_balance || 0;
            const deadline = new Date(debt.payment_deadline);
            document.getElementById('debtDeadlineField').value = deadline.toISOString().slice(0, 10);
            const nextPay = new Date(debt.next_payment_date);
            document.getElementById('debtNextPayField').value = nextPay.toISOString().slice(0, 10);
            document.getElementById('debtStatusField').value = debt.status || 'pending';

            document.getElementById('debtModalTitle').textContent = 'Delete Debt';
            document.getElementById('debtModalSubtitle').textContent = 'Warning — irreversible action';
            document.getElementById('debtSubmitText').textContent = 'Delete Debt';
            document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-trash';
            document.getElementById('debtSubmitBtn').classList.add('hidden');
            document.getElementById('debtSubmitBtn').style.display = 'none';
            document.querySelectorAll('#debtForm input, #debtForm select, #debtForm textarea').forEach(el => el.disabled = true);
            document.getElementById('deleteConfirmArea').classList.remove('hidden');

            modal.classList.remove('hidden');
            setTimeout(() => {
                modal.classList.add('opacity-100');
                modal.children[0].classList.remove('scale-95');
                modal.children[0].classList.add('scale-100');
            }, 10);
        }).catch(err => {
            console.error(err);
            showToast('Failed to load debt data', 'error');
        });
    }

    function cancelDelete() {
        isDeleteMode = false;
        if (isEditMode) {
            document.getElementById('deleteConfirmArea').classList.add('hidden');
            document.getElementById('debtSubmitBtn').classList.remove('hidden');
            document.getElementById('debtSubmitBtn').style.display = '';
            document.getElementById('debtModalTitle').textContent = 'Edit Debt';
            document.getElementById('debtModalSubtitle').textContent = 'Modify receivable record';
            document.getElementById('debtSubmitText').textContent = 'Save Changes';
            document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-check';
        } else {
            closeDebtModal();
        }
    }

    async function confirmDelete() {
        if (!currentDebtId) return;
        try {
            const response = await fetch(\`/api/debts/\${currentDebtId}\`, { method: 'DELETE' });
            if (!response.ok) throw new Error('Failed to delete');
            closeDebtModal();
            fetchDebts(true);
            showToast('Debt deleted successfully', 'success');
        } catch (err) {
            console.error(err);
            showToast('Failed to delete debt', 'error');
        }
    }

    // Form Submission
    document.getElementById('debtForm').addEventListener('submit', async (e) => {
        e.preventDefault();
        if (isDeleteMode) return;

        const formData = new FormData(e.target);
        const data = Object.fromEntries(formData.entries());
        delete data.id;

        data.remaining_balance = parseFloat(data.remaining_balance) || 0;
        data.payment_deadline = new Date(data.payment_deadline).toISOString();
        data.next_payment_date = new Date(data.next_payment_date).toISOString();

        const submitBtn = document.getElementById('debtSubmitBtn');
        const originalText = submitBtn.innerHTML;
        submitBtn.disabled = true;
        submitBtn.innerHTML = '<i class="fas fa-spinner fa-spin"></i> Processing...';

        try {
            let response;
            if (isEditMode && currentDebtId) {
                response = await fetch(\`/api/debts/\${currentDebtId}\`, {
                    method: 'PUT',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(data)
                });
            } else {
                response = await fetch('/api/debts/', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(data)
                });
            }

            if (response.ok) {
                closeDebtModal();
                fetchDebts(true);
                showToast(isEditMode ? 'Debt updated successfully' : 'Debt created successfully', 'success');
                e.target.reset();
            } else {
                const err = await response.json();
                showToast(err.error || 'Operation failed', 'error');
                submitBtn.disabled = false;
                submitBtn.innerHTML = originalText;
            }
        } catch (err) {
            console.error(err);
            showToast('Operation failed', 'error');
            submitBtn.disabled = false;
            submitBtn.innerHTML = originalText;
        }
    });

    // Toast System
    function showToast(message, type) {
        const toast = document.getElementById('toast');
        const toastInner = document.getElementById('toastInner');
        const toastIcon = document.getElementById('toastIcon');
        const toastMsg = document.getElementById('toastMessage');

        toastMsg.textContent = message;
        if (type === 'success') {
            toastInner.className = 'px-5 py-3 rounded-xl shadow-2xl border flex items-center gap-3 min-w-[280px] transform transition-all duration-300 translate-x-full opacity-0 bg-emerald-50 border-emerald-200 text-emerald-700';
            toastIcon.className = 'fas fa-check-circle text-emerald-500 text-sm';
        } else {
            toastInner.className = 'px-5 py-3 rounded-xl shadow-2xl border flex items-center gap-3 min-w-[280px] transform transition-all duration-300 translate-x-full opacity-0 bg-rose-50 border-rose-200 text-rose-700';
            toastIcon.className = 'fas fa-exclamation-circle text-rose-500 text-sm';
        }

        toast.classList.remove('hidden');
        setTimeout(() => {
            toastInner.classList.remove('translate-x-full', 'opacity-0');
            toastInner.classList.add('translate-x-0', 'opacity-100');
        }, 10);

        setTimeout(() => {
            toastInner.classList.remove('translate-x-0', 'opacity-100');
            toastInner.classList.add('translate-x-full', 'opacity-0');
            setTimeout(() => toast.classList.add('hidden'), 300);
        }, 3500);
    }

    // Search & Scroll
    let debounce;
    searchInput.addEventListener('input', (e) => {
        searchTerm = e.target.value;
        clearTimeout(debounce);
        debounce = setTimeout(() => fetchDebts(true), 400);
    });

    const observer = new IntersectionObserver((entries) => {
        if (entries[0].isIntersecting && hasMore && !loading) fetchDebts();
    }, { threshold: 0.1 });
    observer.observe(loadMoreTrigger);

    fetchDebts();
</script>`;

content = beforeScript + newScript + afterScript;

// 4. Insert toast notification HTML before </body>
const toastHtml = `<!-- Toast Notification -->
<div id="toast" class="fixed top-6 right-6 z-[200] hidden">
    <div class="px-5 py-3 rounded-xl shadow-2xl border flex items-center gap-3 min-w-[280px] transform transition-all duration-300 translate-x-full opacity-0"
        id="toastInner">
        <i id="toastIcon" class="fas fa-check-circle text-sm"></i>
        <span id="toastMessage" class="text-[11px] font-black uppercase tracking-widest"></span>
    </div>
</div>

`;

const bodyEnd = content.indexOf('</body>');
if (bodyEnd !== -1) {
    content = content.substring(0, bodyEnd) + toastHtml + content.substring(bodyEnd);
}

// 5. Insert modal HTML before the toast/</body>
// Actually, let's insert the modal before the first <script> tag
const modalHtml = `<!-- Debt Modal (Create / Edit / Delete) -->
<div id="debtModal"
    class="fixed inset-0 z-[100] hidden bg-slate-900/40 backdrop-blur-sm flex items-center justify-center p-4 transition-all duration-300 opacity-0">
    <div class="bg-white w-full max-w-lg max-h-[90vh] rounded-2xl shadow-2xl transform scale-95 transition-all duration-300 overflow-hidden flex flex-col">
        <div class="px-6 py-5 border-b border-slate-100 flex items-center justify-between bg-slate-50/30 shrink-0">
            <div class="flex flex-col gap-0.5">
                <h3 id="debtModalTitle" class="text-sm font-black text-slate-900 uppercase tracking-widest">New Debt</h3>
                <span id="debtModalSubtitle" class="text-[10px] font-bold text-slate-400 uppercase tracking-widest">Register a new receivable</span>
            </div>
            <button onclick="closeDebtModal()" class="text-slate-400 hover:text-slate-600 transition-colors">
                <i class="fas fa-times"></i>
            </button>
        </div>
        <div class="p-6 flex-1 overflow-y-auto sidebar-scrollbar">
            <form id="debtForm" class="space-y-5">
                <input type="hidden" name="id" id="debtIdField">
                <input type="hidden" name="client_id" id="debtClientIdField">
                <input type="hidden" name="car_id" id="debtCarIdField">

                <div class="grid grid-cols-2 gap-4">
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Client</label>
                        <input type="text" id="debtClientDisplay" readonly placeholder="Select client"
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg bg-slate-50 text-slate-500 cursor-not-allowed">
                    </div>
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Vehicle</label>
                        <input type="text" id="debtCarDisplay" readonly placeholder="Select vehicle"
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg bg-slate-50 text-slate-500 cursor-not-allowed">
                    </div>
                </div>

                <div class="grid grid-cols-2 gap-4">
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Remaining Balance (UGX) *</label>
                        <input type="number" name="remaining_balance" id="debtBalanceField" required placeholder="0"
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all">
                    </div>
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Status</label>
                        <select name="status" id="debtStatusField"
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all bg-white">
                            <option value="pending">Pending</option>
                            <option value="partial">Partial</option>
                            <option value="paid">Paid</option>
                            <option value="defaulted">Defaulted</option>
                        </select>
                    </div>
                </div>

                <div class="grid grid-cols-2 gap-4">
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Payment Deadline *</label>
                        <input type="date" name="payment_deadline" id="debtDeadlineField" required
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all">
                    </div>
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Next Payment Date</label>
                        <input type="date" name="next_payment_date" id="debtNextPayField"
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all">
                    </div>
                </div>

                <div id="deleteConfirmArea" class="hidden pt-3 border-t border-red-100">
                    <p class="text-[10px] font-bold text-rose-600 uppercase tracking-widest mb-3">
                        <i class="fas fa-exclamation-triangle mr-1"></i> Are you sure? This cannot be undone.
                    </p>
                    <div class="flex items-center gap-3">
                        <button type="button" onclick="cancelDelete()"
                            class="flex-1 py-2.5 rounded-xl text-xs font-black text-slate-500 bg-slate-50 hover:bg-slate-100 uppercase transition-all">
                            Cancel
                        </button>
                        <button type="button" onclick="confirmDelete()"
                            class="flex-[2] py-2.5 rounded-xl text-xs font-black text-white bg-rose-600 hover:bg-rose-700 uppercase transition-all flex items-center justify-center gap-2">
                            <i class="fas fa-trash"></i>
                            Delete Debt
                        </button>
                    </div>
                </div>

                <div class="flex items-center gap-3 pt-2">
                    <button type="button" onclick="closeDebtModal()"
                        class="flex-1 py-2.5 rounded-xl text-xs font-black text-slate-500 bg-slate-50 hover:bg-slate-100 uppercase transition-all">
                        Cancel
                    </button>
                    <button type="submit" id="debtSubmitBtn"
                        class="flex-[2] py-2.5 rounded-xl text-xs font-black text-white bg-slate-900 hover:bg-slate-800 uppercase shadow-lg transition-all flex items-center justify-center gap-2">
                        <i class="fas fa-plus"></i>
                        <span id="debtSubmitText">Create Debt</span>
                    </button>
                </div>
            </form>
        </div>
    </div>
</div>

`;

// Insert modal HTML before the first <script> tag
const firstScriptIdx = content.indexOf('<script>');
if (firstScriptIdx !== -1) {
    content = content.substring(0, firstScriptIdx) + modalHtml + content.substring(firstScriptIdx);
}

fs.writeFileSync(filePath, content, 'utf8');
console.log('debts.html updated successfully');
