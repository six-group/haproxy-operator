package instance

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	configv1alpha1 "github.com/six-group/haproxy-operator/apis/config/v1alpha1"
	proxyv1alpha1 "github.com/six-group/haproxy-operator/apis/proxy/v1alpha1"
	"github.com/six-group/haproxy-operator/pkg/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/uuid"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("Reconcile", Label("controller"), func() {
	Context("Reconcile", func() {
		var (
			scheme   *runtime.Scheme
			ctx      context.Context
			proxy    *proxyv1alpha1.Instance
			initObjs []client.Object
		)

		BeforeEach(func() {
			scheme = runtime.NewScheme()
			Ω(clientgoscheme.AddToScheme(scheme)).ShouldNot(HaveOccurred())
			Ω(configv1alpha1.AddToScheme(scheme)).ShouldNot(HaveOccurred())
			Ω(proxyv1alpha1.AddToScheme(scheme)).ShouldNot(HaveOccurred())

			ctx = context.Background()

			labels := map[string]string{
				"label-test": "ok",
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
						},
					},
					Network: proxyv1alpha1.Network{
						HostIPs: map[string]string{
							"host1": "10.158.182.27",
						},
					},
					Labels: labels,
					Env: map[string]string{
						"WATCH_PATH":    "/a/b",
						"SHUTDOWN_WAIT": "15m",
					},
				},
			}

			initObjs = []client.Object{proxy}
		})

		It("create statefulset", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}
			err := r.reconcileStatefulSet(ctx, proxy)
			Ω(err).ShouldNot(HaveOccurred())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).ShouldNot(HaveOccurred())
			Ω(statefulSet.Spec.Template.ObjectMeta.Labels["app.kubernetes.io/name"]).Should(Equal(proxy.Name + "-haproxy"))
			Ω(statefulSet.Spec.Template.ObjectMeta.Labels["label-test"]).Should(Equal("ok"))
			Ω(statefulSet.Spec.Template.Spec.InitContainers).Should(HaveLen(1))
			Ω(statefulSet.Spec.Template.Spec.InitContainers[0].Args[0]).Should(ContainSubstring("10.158.182.27"))
			Ω(statefulSet.Spec.Template.Spec.InitContainers[0].Args[0]).Should(Equal("\nif [ \"$HOSTNAME\" = \"host1\" ]\n" +
				"then\n  i=0\n  while [ $(ip a show to '10.158.182.27' | wc -l) -eq 0 ]\n  do\n    ((i=i+1))\n    if [ \"$i\" -gt \"20\" ]\n" +
				"      then echo 'timeout waiting for IP 10.158.182.27, aborting'\n      exit 1\n    fi\n    echo 'waiting for IP 10.158.182.27 to be assigned...'\n" +
				"    sleep 5\n  done\n\n  echo 'IP 10.158.182.27 assignment verified, waiting 5 seconds before continuing...'\n\n" +
				"  sleep 5\n\n  echo -n \"BIND_ADDRESS=10.158.182.27\" > /var/lib/haproxy/run/env\n  cat /var/lib/haproxy/run/env\n  exit 0\nfi\n\nexit 1\n"))
			Ω(statefulSet.Spec.Template.Spec.Containers[0].Env).Should(HaveLen(4))
		})

		It("adds additional volumes and volume mounts to the haproxy container", func() {
			proxy.Spec.Volumes = []corev1.Volume{
				{
					Name: "trust-bundle",
					VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: "trust-bundle"},
							Items: []corev1.KeyToPath{
								{Key: "ca-bundle.crt", Path: "ca-certificates.crt"},
							},
						},
					},
				},
			}
			proxy.Spec.VolumeMounts = []corev1.VolumeMount{
				{
					Name:      "trust-bundle",
					MountPath: "/etc/ssl/certs/ca-certificates.crt",
					SubPath:   "ca-certificates.crt",
					ReadOnly:  true,
				},
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}

			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).Should(Succeed())
			podSpec := statefulSet.Spec.Template.Spec

			Ω(podSpec.Volumes).Should(ContainElement(proxy.Spec.Volumes[0]))
			// operator managed volumes must be preserved
			volumeNames := []string{}
			for _, v := range podSpec.Volumes {
				volumeNames = append(volumeNames, v.Name)
			}
			Ω(volumeNames).Should(ContainElements("haproxy-run", "haproxy-config", "trust-bundle"))

			Ω(podSpec.Containers[0].Name).Should(Equal("haproxy"))
			Ω(podSpec.Containers[0].VolumeMounts).Should(ContainElement(proxy.Spec.VolumeMounts[0]))
			mountNames := []string{}
			for _, m := range podSpec.Containers[0].VolumeMounts {
				mountNames = append(mountNames, m.Name)
			}
			Ω(mountNames).Should(ContainElements("haproxy-run", "haproxy-config", "trust-bundle"))

			// the additional mounts are only added to the haproxy container
			Ω(podSpec.Containers).Should(HaveLen(2))
			for _, m := range podSpec.Containers[1].VolumeMounts {
				Ω(m.Name).ShouldNot(Equal("trust-bundle"))
			}
		})

		It("does not add additional volumes or volume mounts by default", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}

			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).Should(Succeed())
			podSpec := statefulSet.Spec.Template.Spec

			// haproxy-run, haproxy-config, rsyslog-config, rsyslog-run
			Ω(podSpec.Volumes).Should(HaveLen(4))
			// haproxy-run, haproxy-config, rsyslog-run
			Ω(podSpec.Containers[0].VolumeMounts).Should(HaveLen(3))
		})

		It("enforces one pod per node when requested", func() {
			proxy.Spec.Placement = &proxyv1alpha1.Placement{EnforcePodAntiAffinity: true}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}

			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).Should(Succeed())
			affinity := statefulSet.Spec.Template.Spec.Affinity
			Ω(affinity).ShouldNot(BeNil())
			Ω(affinity.PodAntiAffinity).ShouldNot(BeNil())
			terms := affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution
			Ω(terms).Should(HaveLen(1))
			Ω(terms[0].TopologyKey).Should(Equal("kubernetes.io/hostname"))
			Ω(terms[0].LabelSelector.MatchLabels).Should(Equal(utils.GetAppSelectorLabels(proxy)))
		})

		It("enforces anti-affinity with pods selected by labels", func() {
			proxy.Spec.Placement = &proxyv1alpha1.Placement{
				EnforcePodAntiAffinity: true,
				AntiAffinity: &proxyv1alpha1.PodAntiAffinityRule{
					Required:    true,
					TopologyKey: "kubernetes.io/hostname",
					MatchLabels: map[string]string{
						"app":   "haproxy",
						"group": "b",
					},
				},
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}

			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).Should(Succeed())
			terms := statefulSet.Spec.Template.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution
			Ω(terms).Should(HaveLen(2))
			Ω(terms[1].TopologyKey).Should(Equal("kubernetes.io/hostname"))
			Ω(terms[1].LabelSelector.MatchLabels).Should(Equal(map[string]string{
				"app":   "haproxy",
				"group": "b",
			}))
		})

		It("adds additional annotations to the haproxy pods", func() {
			proxy.Spec.Annotations = map[string]string{
				"example.com/annotation-a": "value-a",
				"example.com/annotation-b": "value-b",
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}

			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).Should(Succeed())
			Ω(statefulSet.Annotations).Should(BeEmpty())
			Ω(statefulSet.Spec.Template.ObjectMeta.Annotations).Should(Equal(map[string]string{
				"example.com/annotation-a": "value-a",
				"example.com/annotation-b": "value-b",
			}))
		})

		It("does not add pod annotations by default", func() {
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}

			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).Should(Succeed())
			Ω(statefulSet.Spec.Template.ObjectMeta.Annotations).Should(BeEmpty())
		})

		It("updates pod annotations when instance annotations change", func() {
			proxy.Spec.Annotations = map[string]string{
				"example.com/annotation-a": "value-a",
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(initObjs...).WithStatusSubresource(initObjs...).Build()
			r := Reconciler{
				Client: cli,
				Scheme: scheme,
			}

			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			proxy.Spec.Annotations = map[string]string{
				"example.com/annotation-b": "value-b",
			}
			Ω(r.reconcileStatefulSet(ctx, proxy)).Should(Succeed())

			statefulSet := &appsv1.StatefulSet{}
			Ω(cli.Get(ctx, client.ObjectKey{Namespace: proxy.Namespace, Name: "bar-foo-haproxy"}, statefulSet)).Should(Succeed())
			Ω(statefulSet.Spec.Template.ObjectMeta.Annotations).Should(Equal(map[string]string{
				"example.com/annotation-b": "value-b",
			}))
		})
	})
})
