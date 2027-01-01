package instance_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	configv1alpha1 "github.com/six-group/haproxy-operator/apis/config/v1alpha1"
	proxyv1alpha1 "github.com/six-group/haproxy-operator/apis/proxy/v1alpha1"
	"github.com/six-group/haproxy-operator/controllers/instance"
	"github.com/six-group/haproxy-operator/pkg/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/uuid"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("Reconcile", Label("controller"), func() {
	Context("Reconcile", func() {
		var (
			scheme            *runtime.Scheme
			ctx               context.Context
			proxy             *proxyv1alpha1.Instance
			backend, backend2 *configv1alpha1.Backend
			listen            *configv1alpha1.Listen
			resolver          *configv1alpha1.Resolver
			secret            *corev1.Secret
			initObjs          []client.Object
			haPod1, haPod2    *corev1.Pod

			frontend, frontendCustomCerts, frontendCustomCerts2,
			frontendCustomCertsEmpty, frontendWithBackendSwitching *configv1alpha1.Frontend
		)

		customCert := "Certificate"
		customCertCA := "CAcertificate"
		customCertKey := "Key"
		customCert2 := "Certificate2"
		customCertCA2 := "CAcertificate2"
		customCertKey2 := "Key2"

		BeforeEach(func() {
			scheme = runtime.NewScheme()
			Ω(clientgoscheme.AddToScheme(scheme)).ShouldNot(HaveOccurred())
			Ω(configv1alpha1.AddToScheme(scheme)).ShouldNot(HaveOccurred())
			Ω(proxyv1alpha1.AddToScheme(scheme)).ShouldNot(HaveOccurred())

			ctx = context.Background()

			labels := map[string]string{
				"label-test": "ok",
			}

			annotations := map[string]string{
				"service.beta.kubernetes.io/aws-load-balancer-scheme": "internet-facing",
			}

			dur, _ := time.ParseDuration("30s")

			secret = &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ssl-cert",
					Namespace: "other-ns",
				},
				Data: map[string][]byte{
					"tls.key": []byte("aa"),
					"tls.crt": []byte("bb"),
				},
			}

			proxy = &proxyv1alpha1.Instance{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "bar-foo",
					Namespace: "foo",
					UID:       uuid.NewUUID(),
				},
				Spec: proxyv1alpha1.InstanceSpec{
					Configuration: proxyv1alpha1.Configuration{
						Global: proxyv1alpha1.GlobalConfiguration{
							Logging: &proxyv1alpha1.GlobalLoggingConfiguration{
								Enabled:      true,
								Address:      "/var/lib/rsyslog/rsyslog.sock",
								Facility:     "local0",
								SendHostname: new(true),
							},
							TuneOptions: &proxyv1alpha1.GlobalTuneOptions{
								Maxrewrite: new(int64(3000)),
								Bufsize:    new(int64(16384)),
							},
							HardStopAfter: &dur,
							Ocsp: &proxyv1alpha1.GlobalOCSPConfiguration{
								Mode:     true,
								MaxDelay: new(int64(3600)),
								MinDelay: new(int64(300)),
								HTTPProxy: &proxyv1alpha1.OcspUpdateOptionsHttpproxy{
									Address: "192.168.0.10",
									Port:    new(int64(8000)),
								},
							},
						},
						LabelSelector: metav1.LabelSelector{MatchLabels: labels},
					},
					Labels: labels,
					Env:    labels,
					Network: proxyv1alpha1.Network{
						Service: proxyv1alpha1.ServiceSpec{
							Enabled:     true,
							Type:        new(corev1.ServiceTypeLoadBalancer),
							Annotations: annotations,
						},
					},
					InitContainers: []corev1.Container{
						{Name: "init", Image: "init-image"},
					},
					Sidecars: []corev1.Container{
						{Name: "init", Image: "init-image"},
					},
				},
			}

			frontend = &configv1alpha1.Frontend{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo-front",
					Namespace: "foo",
					Labels:    labels,
				},
			}

			val := "123456789"
			pemCert := strings.Join([]string{customCertKey, customCert, customCertCA}, "\n\n")

			frontendCustomCerts = &configv1alpha1.Frontend{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fe-https-tls-termination",
					Namespace: "foo",
					Labels:    labels,
				},
				Spec: configv1alpha1.FrontendSpec{
					Binds: []configv1alpha1.Bind{
						{
							Address:     "unix@/var/lib/haproxy/run/local.sock",
							Port:        9443,
							Name:        "https",
							AcceptProxy: new(true),
							Hidden:      new(true),
							SSL: &configv1alpha1.SSL{
								Enabled: true,
							},
							SSLCertificateList: &configv1alpha1.CertificateList{
								Name: "cert_list",
								Elements: []configv1alpha1.CertificateListElement{
									{
										Certificate: configv1alpha1.SSLCertificate{
											Name:  "route.name4",
											Value: &pemCert,
										},
										SNIFilter: "route.host4",
										Alpn:      []string{"h2", "http/1.0"},
										Ocsp:      true,
									},
								},
							},
						},
					},
				},
			}

			frontendCustomCerts2 = &configv1alpha1.Frontend{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fe-https-tls-termination2",
					Namespace: "foo",
					Labels:    labels,
				},
				Spec: configv1alpha1.FrontendSpec{
					Binds: []configv1alpha1.Bind{
						{
							Address:     "unix@/var/lib/haproxy/run/local.sock",
							Port:        9443,
							Name:        "https",
							AcceptProxy: new(true),
							Hidden:      new(true),
							SSL: &configv1alpha1.SSL{
								Enabled: true,
							},
							SSLCertificateList: &configv1alpha1.CertificateList{
								Name:          "cert_list",
								LabelSelector: metav1.SetAsLabelSelector(labels),
							},
						},
					},
				},
			}

			frontendCustomCertsEmpty = &configv1alpha1.Frontend{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fe-https-tls-termination-empty",
					Namespace: "foo",
					Labels:    labels,
				},
				Spec: configv1alpha1.FrontendSpec{
					Binds: []configv1alpha1.Bind{
						{
							Address:     "unix@/var/lib/haproxy/run/local.sock",
							Port:        9443,
							Name:        "https",
							AcceptProxy: new(true),
							Hidden:      new(true),
							SSL: &configv1alpha1.SSL{
								Enabled: true,
							},
						},
					},
				},
			}

			be := configv1alpha1.BackendReference{
				RegexMapping: &configv1alpha1.RegexBackendMapping{
					Name:      "be-https-passthrough",
					Parameter: "req.ssl_sni,lower",
					LabelSelector: metav1.LabelSelector{
						MatchLabels: labels,
					},
				},
			}
			frontendWithBackendSwitching = &configv1alpha1.Frontend{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fe-https-with-backend-switching",
					Namespace: "foo",
					Labels:    labels,
				},
				Spec: configv1alpha1.FrontendSpec{
					Binds: []configv1alpha1.Bind{
						{
							Address:     "unix@/var/lib/haproxy/run/local.sock",
							Port:        9443,
							Name:        "https",
							AcceptProxy: new(true),
							Hidden:      new(true),
							SSL: &configv1alpha1.SSL{
								Enabled: true,
							},
						},
					},
					BackendSwitching: []configv1alpha1.BackendSwitchingRule{
						{
							Rule: configv1alpha1.Rule{
								ConditionType: "if",
								Condition:     be.RegexMapping.FoundCondition(),
							},
							Backend: be,
						},
					},
				},
			}

			backend = &configv1alpha1.Backend{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo-back",
					Namespace: "foo",
					Labels:    labels,
				},
				Spec: configv1alpha1.BackendSpec{
					HostRegex: "aaaa\\.com/\\.?(:[0-9]+)?(/.*)?",
					HostCertificate: &configv1alpha1.CertificateListElement{
						Certificate: configv1alpha1.SSLCertificate{
							Name:  "route.name",
							Value: &pemCert,
						},
						SNIFilter: "route.host",
					},
					Servers: []configv1alpha1.Server{
						{
							Name:    "server",
							Port:    80,
							Address: "localhost",
							ServerParams: configv1alpha1.ServerParams{
								SSL: &configv1alpha1.SSL{
									Enabled: true,
									Verify:  "required",
									CACertificate: &configv1alpha1.SSLCertificate{
										Name:  "test-ca.crt",
										Value: &val,
									},
									Alpn: []string{"h2", "http/1.0"},
								},
								VerifyHost: "routername.namespace.svc",
								Weight:     new(int64(256)),
								Check: &configv1alpha1.Check{
									Enabled: true,
									Inter:   &metav1.Duration{Duration: 5 * time.Second},
								},
							},
						},
					},
				},
			}

			pemCert2 := strings.Join([]string{customCertKey2, customCert2, customCertCA2}, "\n\n")

			backend2 = &configv1alpha1.Backend{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo-back2",
					Namespace: "foo",
					Labels:    labels,
				},
				Spec: configv1alpha1.BackendSpec{
					HostRegex: "zzzz\\.com/\\.?(:[0-9]+)?(/.*)?",
					HostCertificate: &configv1alpha1.CertificateListElement{
						Certificate: configv1alpha1.SSLCertificate{
							Name:  "route.name2",
							Value: &pemCert2,
						},
						SNIFilter: "route.host2",
						Alpn:      []string{"h2", "http/1.0"},
						Ocsp:      true,
						OcspFile: &configv1alpha1.OcspFile{
							Name:  "route.name2",
							Value: new(string("OCSP Response Data: ...")),
						},
					},
					Servers: []configv1alpha1.Server{
						{
							Name:    "server",
							Port:    80,
							Address: "localhost",
							ServerParams: configv1alpha1.ServerParams{
								SSL: &configv1alpha1.SSL{
									Enabled: true,
									Verify:  "required",
									CACertificate: &configv1alpha1.SSLCertificate{
										Name:  "test-ca.crt",
										Value: &val,
									},
									Alpn: []string{"h2", "http/1.0"},
								},
								VerifyHost: "routername.namespace.svc",
								Weight:     new(int64(256)),
								Check: &configv1alpha1.Check{
									Enabled: true,
									Inter:   &metav1.Duration{Duration: 5 * time.Second},
								},
							},
						},
					},
				},
			}

			listen = &configv1alpha1.Listen{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo-listen",
					Namespace: "foo",
					Labels:    labels,
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion: proxyv1alpha1.GroupVersion.String(),
							Kind:       "Instance",
							Name:       proxy.Name,
							UID:        proxy.UID,
						},
					},
				},
				Spec: configv1alpha1.ListenSpec{
					Binds: []configv1alpha1.Bind{
						{
							Address:     "${BIND_ADDRESS}",
							Port:        int32(20005),
							Name:        fmt.Sprintf("tcp-%d", 20005),
							AcceptProxy: new(true),
							Hidden:      new(true),
							SSL: &configv1alpha1.SSL{
								Enabled: true,
							},
							SSLCertificateList: &configv1alpha1.CertificateList{
								Name: "cert_list",
								Elements: []configv1alpha1.CertificateListElement{
									{Certificate: configv1alpha1.SSLCertificate{
										Name: "tls.crt",
										ValueFrom: []configv1alpha1.SSLCertificateValueFrom{
											{SecretKeyExternalRef: &configv1alpha1.SecretKeySelectorExternal{
												SecretReference: corev1.SecretReference{
													Name:      secret.Name,
													Namespace: secret.Namespace,
												},
												Key: "tls.crt",
											}},
											{SecretKeyExternalRef: &configv1alpha1.SecretKeySelectorExternal{
												SecretReference: corev1.SecretReference{
													Name:      "ssl-cert",
													Namespace: "other-ns",
												},
												Key: "tls.key",
											}},
										},
									}},
								},
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"config.haproxy.com/frontend": "li-tcp",
									},
								},
							},
						},
					},
					Servers: []configv1alpha1.Server{
						{
							Name:    "routeName",
							Address: fmt.Sprintf("%s.%s.svc.cluster.local", "routeName", "routeNamespace"),
							Port:    8443,
							ServerParams: configv1alpha1.ServerParams{
								SSL: &configv1alpha1.SSL{
									Enabled: true,
									Verify:  "required",
									Alpn:    []string{"http/1.1", "h2"},
								},
								Weight:     new(int64(256)),
								VerifyHost: "routeName" + "." + "routeName" + ".svc",
								InitAddr:   new("none"),
								Check: &configv1alpha1.Check{
									Enabled: true,
									Inter:   &metav1.Duration{Duration: 500 * time.Millisecond},
								},
								Resolvers: &corev1.LocalObjectReference{
									Name: fmt.Sprintf("dns-%s", "routeNamespace"),
								},
							},
						},
					},
					HostCertificate: &configv1alpha1.CertificateListElement{
						Certificate: configv1alpha1.SSLCertificate{
							Name:  "route.name.tcp",
							Value: &pemCert2,
						},
						SNIFilter: "route.host.tcp",
						Alpn:      []string{"h2", "http/1.0"},
						Ocsp:      true,
						OcspFile: &configv1alpha1.OcspFile{
							Name:  "route.name.tcp",
							Value: new(string("OCSP Response Data: ...")),
						},
					},
				},
			}

			resolver = &configv1alpha1.Resolver{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "bar-foo-res",
					Namespace: "foo",
					UID:       uuid.NewUUID(),
					Labels:    labels,
				},
				Spec: configv1alpha1.ResolverSpec{
					ParseResolvConf: new(true),
					Hold: &configv1alpha1.Hold{
						Nx:    &metav1.Duration{Duration: 500 * time.Millisecond},
						Valid: &metav1.Duration{Duration: 1 * time.Second},
					},
				},
			}

			haPod1 = &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "haproxy-0",
					Namespace: "foo",
					Labels: map[string]string{
						"app.kubernetes.io/name": utils.GetServiceAndStatefulsetName(proxy),
					},
				},
			}

			haPod2 = &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "haproxy-1",
					Namespace: "foo",
					Labels: map[string]string{
						"app.kubernetes.io/name": utils.GetServiceAndStatefulsetName(proxy),
					},
				},
			}

			initObjs = []client.Object{proxy, frontend, frontendCustomCerts, frontendCustomCerts2, frontendCustomCertsEmpty, backend, backend2, resolver, secret, haPod1, haPod2}
		})

		It("should deploy haproxy instance", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			Ω(cli.Get(ctx, client.ObjectKeyFromObject(proxy), proxy)).ShouldNot(HaveOccurred())
			Ω(proxy.Status.Phase).Should(Equal(proxyv1alpha1.InstancePhaseRunning))
			Ω(proxy.Status.Error).Should(BeEmpty())

			service := &corev1.Service{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: utils.GetServiceAndStatefulsetName(proxy)}, service)).ShouldNot(HaveOccurred())
			Ω(service.Spec.Type).Should(Equal(corev1.ServiceTypeLoadBalancer))
			Ω(service.Annotations["service.beta.kubernetes.io/aws-load-balancer-scheme"]).Should(Equal("internet-facing"))
			Ω(service.Spec.Selector["app.kubernetes.io/name"]).Should(Equal(proxy.Name + "-haproxy"))

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			Ω(string(secret.Data["haproxy.cfg"])).Should(Equal(haproxyConfig))

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).ShouldNot(HaveOccurred())
			Ω(statefulSet.Spec.Template.ObjectMeta.Labels["app.kubernetes.io/name"]).Should(Equal(proxy.Name + "-haproxy"))
			Ω(statefulSet.Spec.Template.ObjectMeta.Labels["label-test"]).Should(Equal("ok"))
			Ω(statefulSet.Spec.Template.Spec.InitContainers).Should(HaveLen(1))
			Ω(statefulSet.Spec.Template.Spec.InitContainers[0].Name).Should(Equal(proxy.Spec.InitContainers[0].Name))
			Ω(statefulSet.Spec.Template.Spec.Containers).Should(HaveLen(3))
			Ω(statefulSet.Spec.Template.Spec.Containers[0].Env).Should(HaveLen(2))
		})

		It("same resource names error", func() {
			backend.Name = "foo"
			frontend.Name = "foo"

			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).Should(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			Ω(cli.Get(ctx, client.ObjectKeyFromObject(proxy), proxy)).ShouldNot(HaveOccurred())
			Ω(proxy.Status.Phase).Should(Equal(proxyv1alpha1.InstancePhaseInternalError))
			Ω(proxy.Status.Error).Should(Equal("name foo already used by resource of kind Frontend"))

			backendRes := &configv1alpha1.Backend{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: backend.Name}, backendRes)).ShouldNot(HaveOccurred())
			Ω(backendRes.Status.Error).Should(Equal(proxy.Status.Error))

			frontendRes := &configv1alpha1.Frontend{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: frontendCustomCerts.Namespace, Name: frontendCustomCerts.Name}, frontendRes)).ShouldNot(HaveOccurred())
			Ω(frontendRes.Status.Phase).Should(Equal(configv1alpha1.StatusPhasePending))
		})

		It("should set status to pending if there is no listens", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(proxy).WithStatusSubresource(proxy).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			Ω(cli.Get(ctx, client.ObjectKeyFromObject(proxy), proxy)).ShouldNot(HaveOccurred())
			Ω(proxy.Status.Phase).Should(Equal(proxyv1alpha1.InstancePhasePending))
			Ω(proxy.Status.Error).ShouldNot(BeEmpty())
		})
		It("should create custom certs", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, listen)...).WithStatusSubresource(append(initObjs, listen)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			Ω(cli.Get(ctx, client.ObjectKeyFromObject(proxy), proxy)).ShouldNot(HaveOccurred())
			Ω(proxy.Status.Phase).Should(Equal(proxyv1alpha1.InstancePhaseRunning))
			Ω(proxy.Status.Error).Should(BeEmpty())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			a := string(secret.Data["haproxy.cfg"])
			Ω(a).Should(Equal(haproxyConfigCerts))
			Ω(string(secret.Data["cert_list.map"])).Should(Equal(
				"/usr/local/etc/haproxy/route.name.crt  route.host \n" +
					"/usr/local/etc/haproxy/route.name.tcp.crt [alpn h2,http/1.0 ocsp-update on ocsp /usr/local/etc/haproxy/route.name.tcp.ocsp] route.host.tcp \n" +
					"/usr/local/etc/haproxy/route.name2.crt [alpn h2,http/1.0 ocsp-update on ocsp /usr/local/etc/haproxy/route.name2.ocsp] route.host2 \n" +
					"/usr/local/etc/haproxy/route.name4.crt [alpn h2,http/1.0 ocsp-update on] route.host4 \n" +
					"/usr/local/etc/haproxy/tls.crt   \n",
			),
			)
			Ω(string(secret.Data["route.name.crt"])).Should(Equal("Key\n\nCertificate\n\nCAcertificate"))
			Ω(string(secret.Data["route.name2.crt"])).Should(Equal("Key2\n\nCertificate2\n\nCAcertificate2"))
			Ω(string(secret.Data["route.name2.ocsp"])).Should(Equal("OCSP Response Data: ..."))
			Ω(string(secret.Data["route.name.tcp.crt"])).Should(Equal("Key2\n\nCertificate2\n\nCAcertificate2"))
			Ω(string(secret.Data["route.name4.crt"])).Should(Equal("Key\n\nCertificate\n\nCAcertificate"))
			Ω(string(secret.Data["route.name.tcp.ocsp"])).Should(Equal("OCSP Response Data: ..."))
		})
		It("should create error files of listens", func() {
			configMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: "error-pages", Namespace: "foo"},
				Data:       map[string]string{"504": "HTTP/1.1 504 Gateway Timeout\r\n\r\nlate"},
			}
			listen.Spec.ErrorFiles = []*configv1alpha1.ErrorFile{
				{Code: 503, File: configv1alpha1.StaticHTTPFile{Name: "sorry", Value: new("HTTP/1.1 503 Service Unavailable\r\n\r\nsorry")}},
				{Code: 504, File: configv1alpha1.StaticHTTPFile{Name: "late.http", ValueFrom: configv1alpha1.ErrorFileValueFrom{
					ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "error-pages"}, Key: "504"},
				}}},
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, listen, configMap)...).WithStatusSubresource(append(initObjs, listen)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			Ω(string(secret.Data["haproxy.cfg"])).Should(ContainSubstring("errorfile 503 /usr/local/etc/haproxy/sorry.http"))
			Ω(string(secret.Data["sorry.http"])).Should(Equal("HTTP/1.1 503 Service Unavailable\r\n\r\nsorry"))
			Ω(string(secret.Data["haproxy.cfg"])).Should(ContainSubstring("errorfile 504 /usr/local/etc/haproxy/late.http"))
			Ω(string(secret.Data["late.http"])).Should(Equal("HTTP/1.1 504 Gateway Timeout\r\n\r\nlate"))
		})
		It("should create certificates of server templates", func() {
			template := func(name string) configv1alpha1.ServerTemplate {
				return configv1alpha1.ServerTemplate{
					Prefix: "app",
					Num:    2,
					FQDN:   "app.foo.svc",
					Port:   8443,
					ServerParams: configv1alpha1.ServerParams{SSL: &configv1alpha1.SSL{
						Enabled:       true,
						Verify:        "required",
						Certificate:   &configv1alpha1.SSLCertificate{Name: name + "-client", Value: new(name + " client")},
						CACertificate: &configv1alpha1.SSLCertificate{Name: name + "-ca", Value: new(name + " ca")},
					}},
				}
			}
			listen.Spec.ServerTemplates = []configv1alpha1.ServerTemplate{template("listen")}
			backend.Spec.ServerTemplates = []configv1alpha1.ServerTemplate{template("backend"), {Prefix: "plain", Num: 1, FQDN: "plain.foo.svc", Port: 8080}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, listen)...).WithStatusSubresource(append(initObjs, listen)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			for _, name := range []string{"listen", "backend"} {
				Ω(string(secret.Data["haproxy.cfg"])).Should(ContainSubstring("ca-file /usr/local/etc/haproxy/" + name + "-ca.crt"))
				Ω(string(secret.Data[name+"-ca.crt"])).Should(Equal(name + " ca"))
				Ω(string(secret.Data[name+"-client.crt"])).Should(Equal(name + " client"))
			}
		})
		It("should create error files of the instance defaults", func() {
			proxy.Spec.Configuration.Defaults.ErrorFiles = []*configv1alpha1.ErrorFile{
				{Code: 503, File: configv1alpha1.StaticHTTPFile{Name: "sorry", Value: new("HTTP/1.1 503 Service Unavailable\r\n\r\nsorry")}},
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, listen)...).WithStatusSubresource(append(initObjs, listen)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			Ω(string(secret.Data["haproxy.cfg"])).Should(ContainSubstring("errorfile 503 /usr/local/etc/haproxy/sorry.http"))
			Ω(string(secret.Data["sorry.http"])).Should(Equal("HTTP/1.1 503 Service Unavailable\r\n\r\nsorry"))
		})
		It("should not create certificates of server templates given by name only", func() {
			backend.Spec.ServerTemplates = []configv1alpha1.ServerTemplate{
				{Prefix: "app", Num: 2, FQDN: "app.foo.svc", Port: 8443, ServerParams: configv1alpha1.ServerParams{SSL: &configv1alpha1.SSL{Enabled: true, CACertificate: &configv1alpha1.SSLCertificate{Name: "ca"}}}},
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, listen)...).WithStatusSubresource(append(initObjs, listen)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			Ω(string(secret.Data["haproxy.cfg"])).Should(ContainSubstring("ca-file /usr/local/etc/haproxy/ca.crt"))
			Ω(secret.Data).ShouldNot(HaveKey("ca.crt"))
		})
		It("should not load certificates of server templates without ssl", func() {
			backend.Spec.ServerTemplates = []configv1alpha1.ServerTemplate{
				{Prefix: "app", Num: 2, FQDN: "app.foo.svc", Port: 8443, ServerParams: configv1alpha1.ServerParams{SSL: &configv1alpha1.SSL{CACertificate: &configv1alpha1.SSLCertificate{Name: "ca", Value: new("unused ca")}}}},
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, listen)...).WithStatusSubresource(append(initObjs, listen)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			Ω(secret.Data).ShouldNot(HaveKey("ca.crt"))
		})
		It("should prefer other certificates over those of server templates", func() {
			template := func(name string) configv1alpha1.ServerTemplate {
				return configv1alpha1.ServerTemplate{Prefix: "app", Num: 2, FQDN: "app.foo.svc", Port: 8443, ServerParams: configv1alpha1.ServerParams{SSL: &configv1alpha1.SSL{Enabled: true, CACertificate: &configv1alpha1.SSLCertificate{Name: name, Value: new("template ca")}}}}
			}
			proxy.Spec.Configuration.Global.AdditionalCertificates = []configv1alpha1.SSLCertificate{{Name: "global", Value: new("global ca")}}
			backend.Spec.Servers = append(backend.Spec.Servers, configv1alpha1.Server{Name: "s1", Address: "localhost", Port: 8443, ServerParams: configv1alpha1.ServerParams{
				SSL: &configv1alpha1.SSL{Enabled: true, CACertificate: &configv1alpha1.SSLCertificate{Name: "server", Value: new("server ca")}},
			}}, configv1alpha1.Server{Name: "s2", Address: "localhost", Port: 8443, ServerParams: configv1alpha1.ServerParams{
				SSL: &configv1alpha1.SSL{Enabled: true, CACertificate: &configv1alpha1.SSLCertificate{Name: "template"}},
			}})
			listen.Spec.ServerTemplates = []configv1alpha1.ServerTemplate{template("global"), template("server")}
			backend.Spec.ServerTemplates = []configv1alpha1.ServerTemplate{template("global"), template("server"), template("template")}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, listen)...).WithStatusSubresource(append(initObjs, listen)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			Ω(string(secret.Data["global.crt"])).Should(Equal("global ca"))
			Ω(string(secret.Data["server.crt"])).Should(Equal("server ca"))
			Ω(string(secret.Data["template.crt"])).Should(Equal("template ca"))
		})
		It("should create backend mapping", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(initObjs, frontendWithBackendSwitching)...).WithStatusSubresource(append(initObjs, frontendWithBackendSwitching)...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			Ω(cli.Get(ctx, client.ObjectKeyFromObject(proxy), proxy)).ShouldNot(HaveOccurred())
			Ω(proxy.Status.Phase).Should(Equal(proxyv1alpha1.InstancePhaseRunning))
			Ω(proxy.Status.Error).Should(BeEmpty())

			secret := &corev1.Secret{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy-config"}, secret)).ShouldNot(HaveOccurred())
			Ω(string(secret.Data["be-https-passthrough.map"])).Should(Equal("^zzzz\\.com/\\.?(:[0-9]+)?(/.*)?$ foo-back2\n^aaaa\\.com/\\.?(:[0-9]+)?(/.*)?$ foo-back"))
		})
		It("add probes", func() {
			proxy.Spec.ReadinessProbe = &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					HTTPGet: &corev1.HTTPGetAction{
						Path:   "/health",
						Port:   intstr.IntOrString{IntVal: 3333},
						Scheme: corev1.URISchemeHTTPS,
					},
				},
				InitialDelaySeconds:           1,
				TimeoutSeconds:                2,
				PeriodSeconds:                 3,
				SuccessThreshold:              4,
				FailureThreshold:              5,
				TerminationGracePeriodSeconds: new(int64(6)),
			}

			proxy.Spec.LivenessProbe = &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					Exec: &corev1.ExecAction{
						Command: []string{"a", "b"},
					},
				},
			}

			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			Ω(cli.Get(ctx, client.ObjectKeyFromObject(proxy), proxy)).ShouldNot(HaveOccurred())
			Ω(proxy.Status.Phase).Should(Equal(proxyv1alpha1.InstancePhaseRunning))
			Ω(proxy.Status.Error).Should(BeEmpty())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).ShouldNot(HaveOccurred())
			Ω(statefulSet.Annotations).Should(BeEmpty())
			Ω(statefulSet.Spec.Template.ObjectMeta.Annotations).Should(BeEmpty())
			Ω(statefulSet.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet).ShouldNot(BeNil())
			Ω(statefulSet.Spec.Template.Spec.Containers[0].ReadinessProbe.Exec).Should(BeNil())
			Ω(statefulSet.Spec.Template.Spec.Containers[0].ReadinessProbe.GRPC).Should(BeNil())
			Ω(statefulSet.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet.Path).Should(Equal("/health"))
			Ω(statefulSet.Spec.Template.Spec.Containers[0].LivenessProbe.Exec).ShouldNot(BeNil())
		})
		It("patch pod annotation", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			Ω(cli.Get(ctx, client.ObjectKeyFromObject(proxy), proxy)).ShouldNot(HaveOccurred())
			Ω(proxy.Status.Phase).Should(Equal(proxyv1alpha1.InstancePhaseRunning))
			Ω(proxy.Status.Error).Should(BeEmpty())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).ShouldNot(HaveOccurred())
			Ω(statefulSet.Annotations).Should(BeEmpty())

			pods := &corev1.PodList{}
			Ω(cli.List(ctx, pods)).ShouldNot(HaveOccurred())
			Ω(pods.Items).ShouldNot(BeEmpty())
			Ω(pods.Items[0].Annotations).ShouldNot(BeEmpty())
		})
		It("adds pod annotations from instance spec", func() {
			proxy.Spec.Annotations = map[string]string{
				"annotation-test": "ok",
			}
			haPod1.Annotations = map[string]string{
				"annotation-test": "ok",
			}

			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).ShouldNot(HaveOccurred())
			Ω(statefulSet.Annotations).Should(BeEmpty())
			Ω(statefulSet.Spec.Template.ObjectMeta.Annotations).Should(Equal(map[string]string{
				"annotation-test": "ok",
			}))

			pod := &corev1.Pod{}
			Ω(cli.Get(ctx, client.ObjectKeyFromObject(haPod1), pod)).ShouldNot(HaveOccurred())
			Ω(pod.Annotations["annotation-test"]).Should(Equal("ok"))
			Ω(pod.Annotations["haproxy.operator/checksum"]).ShouldNot(BeEmpty())
		})
		It("add pdb", func() {
			proxy.Spec.PodDisruptionBudget.MaxUnavailable = &intstr.IntOrString{IntVal: 2}
			proxy.Spec.PodDisruptionBudget.MinAvailable = &intstr.IntOrString{IntVal: 3}

			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			pdb := &policyv1.PodDisruptionBudget{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, pdb)).ShouldNot(HaveOccurred())
			Ω(pdb.Spec.MaxUnavailable.IntVal).Should(BeEquivalentTo(2))
			Ω(pdb.Spec.MinAvailable.IntVal).Should(BeEquivalentTo(3))
			Ω(pdb.Spec.Selector.MatchLabels).ShouldNot(BeEmpty())
		})
		It("remove duplicate port", func() {
			feAdd1 := frontendCustomCerts2.DeepCopy()
			feAdd1.Name = "additional1"
			feAdd1.Spec.Binds[0].Hidden = new(false)

			feAdd2 := frontendCustomCerts2.DeepCopy()
			feAdd2.Name = "additional2"
			feAdd2.Spec.Binds[0].Hidden = new(false)

			initObjs = append(initObjs, feAdd1, feAdd2)

			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := instance.Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: proxy.Name, Namespace: proxy.Namespace}})
			Ω(err).ShouldNot(HaveOccurred())
			Ω(result).ShouldNot(BeNil())

			service := &corev1.Service{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: utils.GetServiceAndStatefulsetName(proxy)}, service)).ShouldNot(HaveOccurred())
			Ω(service.Spec.Ports).Should(HaveLen(1))
			Ω(service.Annotations["service.beta.kubernetes.io/aws-load-balancer-scheme"]).Should(Equal("internet-facing"))
		})
	})
})

var (
	haproxyConfig = `
global
  tune.bufsize 16k
  tune.maxrewrite 3000
  hard-stop-after 30000
  log /var/lib/rsyslog/rsyslog.sock local0
  log-send-hostname
  ocsp-update.disable off
  ocsp-update.httpproxy 192.168.0.10:8000
  ocsp-update.mindelay 300
  ocsp-update.maxdelay 3600
  ocsp-update.mode on

defaults haproxy_defaults

resolvers bar-foo-res
  hold nx 500
  hold valid 1000
  timeout resolve 1000
  timeout retry 1000
  parse-resolv-conf
  resolve_retries 3

frontend fe-https-tls-termination
  bind unix@/var/lib/haproxy/run/local.sock:9443 name https ssl accept-proxy crt-list /usr/local/etc/haproxy/cert_list.map

frontend fe-https-tls-termination-empty
  bind unix@/var/lib/haproxy/run/local.sock:9443 name https ssl accept-proxy

frontend fe-https-tls-termination2
  bind unix@/var/lib/haproxy/run/local.sock:9443 name https ssl accept-proxy crt-list /usr/local/etc/haproxy/cert_list.map

frontend foo-front

backend foo-back
  server server localhost:80 check ssl alpn h2,http/1.0 ca-file /usr/local/etc/haproxy/test-ca.crt inter 5000 verify required verifyhost routername.namespace.svc weight 256

backend foo-back2
  server server localhost:80 check ssl alpn h2,http/1.0 ca-file /usr/local/etc/haproxy/test-ca.crt inter 5000 verify required verifyhost routername.namespace.svc weight 256
`
	haproxyConfigCerts = `
global
  tune.bufsize 16k
  tune.maxrewrite 3000
  hard-stop-after 30000
  log /var/lib/rsyslog/rsyslog.sock local0
  log-send-hostname
  ocsp-update.disable off
  ocsp-update.httpproxy 192.168.0.10:8000
  ocsp-update.mindelay 300
  ocsp-update.maxdelay 3600
  ocsp-update.mode on

defaults haproxy_defaults

resolvers bar-foo-res
  hold nx 500
  hold valid 1000
  timeout resolve 1000
  timeout retry 1000
  parse-resolv-conf
  resolve_retries 3

frontend fe-foo-listen
  bind ${BIND_ADDRESS}:20005 name tcp-20005 ssl accept-proxy crt-list /usr/local/etc/haproxy/cert_list.map
  default_backend be-foo-listen

frontend fe-https-tls-termination
  bind unix@/var/lib/haproxy/run/local.sock:9443 name https ssl accept-proxy crt-list /usr/local/etc/haproxy/cert_list.map

frontend fe-https-tls-termination-empty
  bind unix@/var/lib/haproxy/run/local.sock:9443 name https ssl accept-proxy

frontend fe-https-tls-termination2
  bind unix@/var/lib/haproxy/run/local.sock:9443 name https ssl accept-proxy crt-list /usr/local/etc/haproxy/cert_list.map

frontend foo-front

backend be-foo-listen
  server routeName routeName.routeNamespace.svc.cluster.local:8443 check ssl alpn http/1.1,h2 init-addr none inter 500 resolvers dns-routeNamespace verify required verifyhost routeName.routeName.svc weight 256

backend foo-back
  server server localhost:80 check ssl alpn h2,http/1.0 ca-file /usr/local/etc/haproxy/test-ca.crt inter 5000 verify required verifyhost routername.namespace.svc weight 256

backend foo-back2
  server server localhost:80 check ssl alpn h2,http/1.0 ca-file /usr/local/etc/haproxy/test-ca.crt inter 5000 verify required verifyhost routername.namespace.svc weight 256
`
)
